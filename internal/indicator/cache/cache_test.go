// SPDX-License-Identifier: AGPL-3.0-only

package cache_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/indicator/cache"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

var (
	t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	in = marketdata.Instrument{ID: 7, Source: "src", Symbol: "AAA", Status: marketdata.StatusActive}
)

const minute = int64(60_000)

func TestLiveBarsMatchAFreshReplay(t *testing.T) {
	r := newRig(t, walk(1, 300), nil)
	h := r.acquire("rsi", map[string]any{"length": 14})
	all := walk(1, 360)
	for _, b := range all[300:] {
		forming := update(b, false)
		forming.C = b.L
		got, ok := h.Value(t.Context(), r.publish(forming))
		if want := fresh(t, "rsi", 14, all[:indexOf(all, b.T)], &forming); !ok || !same(got, want) {
			t.Fatalf("forming bar %d: got %v %v, want %v", b.T, got[0], ok, want[0])
		}
		if got, ok := h.Value(t.Context(), r.publish(update(b, true))); !ok || !same(got, fresh(t, "rsi", 14, all[:indexOf(all, b.T)+1], nil)) {
			t.Fatalf("closed bar %d: got %v %v", b.T, got[0], ok)
		}
		if _, ok := h.Value(t.Context(), forming); ok {
			t.Fatalf("a forming update of the closed bar %d got a value", b.T)
		}
	}
	r.store.upsert(all[300:]...)
	r.expectSeries(t, "rsi", 14, all, all)
}

func TestACorrectionReplaysFromTheSnapshotBeforeIt(t *testing.T) {
	// 7000 stored bars: the series loads the newest RingSize+WarmUp, and 1500
	// live bars make it trim its ring to start at a snapshot.
	all := walk(2, 8500)
	loaded := all[7000-(cache.RingSize+14) : 7000]
	r := newRig(t, all[:7000], nil)
	h := r.acquire("rsi", map[string]any{"length": 14})
	for _, b := range all[7000:] {
		r.publish(update(b, true))
	}
	r.store.upsert(all[7000:]...)
	if _, ok := h.Value(t.Context(), update(all[len(all)-1], true)); !ok {
		t.Fatal("the last live bar was not processed")
	}
	held := append(slices.Clone(loaded), all[7000:]...)

	for _, k := range []int{len(held) - 1, len(held) - 2, len(held) - 1200, len(held) - cache.RingSize + 10} {
		corrected := held[k]
		corrected.C, corrected.Rev = corrected.C*1.01, corrected.Rev+1
		corrected.H = max(corrected.H, corrected.C)
		held[k] = corrected
		if _, ok := h.Value(t.Context(), r.publish(update(corrected, true))); !ok {
			t.Fatalf("correction of bar %d was not applied", k)
		}
		r.store.upsert(corrected)
		r.expectSeries(t, "rsi", 14, held, held[len(held)-2000:])
	}
}

func TestABackfillReplaysTheRecoveredBars(t *testing.T) {
	for _, through := range []string{"gap notice", "handle"} {
		t.Run(through, func(t *testing.T) {
			all := walk(3, 1300)
			hole := marketdata.Range{From: all[1100].T, To: all[1103].T}
			stored := slices.Concat(all[:1100], all[1103:1200])
			r := newRig(t, stored, nil)
			h := r.acquire("ema", map[string]any{"length": 50})
			for _, b := range all[1200:] {
				r.publish(update(b, true))
			}
			if _, ok := h.Value(t.Context(), update(all[len(all)-1], true)); !ok {
				t.Fatal("the last live bar was not processed")
			}
			r.store.upsert(all[1100:]...)
			gap := marketdata.Gap{Series: marketdata.Series{InstrumentID: in.ID, TF: marketdata.TF1m}, Range: hole, Status: marketdata.GapBackfilled}
			if through == "handle" {
				for range 2 {
					if err := h.Backfilled(t.Context(), gap); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				events := r.events.SubscribeLossless(cache.Topic(h.Key()))
				defer events.Close()
				r.gaps.Publish(marketdata.CandleTopic(in.ID, marketdata.TF1m), gap)
				for {
					e, err := events.Next(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					if e.T == all[len(all)-1].T {
						break
					}
				}
			}
			r.expectSeries(t, "ema", 50, all, all[1000:])
		})
	}
}

func TestTheNewestClosedBarPublishedBeforeTheSeriesIsKept(t *testing.T) {
	all := walk(4, 101)
	r := newRig(t, all[:100], nil)
	// Published before the series exists, and not stored yet.
	last := r.publish(update(all[100], true))
	h := r.acquire("sma", map[string]any{"length": 20})
	got, ok := h.Value(t.Context(), last)
	if want := fresh(t, "sma", 20, all, nil); !ok || !same(got, want) {
		t.Fatalf("got %v %v, want %v", got[0], ok, want[0])
	}
}

func TestABarArrivingAgainIsKeptOnce(t *testing.T) {
	all := walk(6, 1300)
	r := newRig(t, all[:1200], nil)
	// The newest stored bar is loaded and seeded, and the bars from 1190 are
	// both loaded and published live.
	r.publish(update(all[1199], true))
	h := r.acquire("ema", map[string]any{"length": 50})
	for _, b := range all[1190:] {
		r.publish(update(b, true))
	}
	if _, ok := h.Value(t.Context(), update(all[len(all)-1], true)); !ok {
		t.Fatal("the last live bar was not processed")
	}
	r.store.upsert(all[1200:]...)
	overlap := marketdata.Range{From: all[1150].T, To: all[1250].T}
	if err := h.Backfilled(t.Context(), marketdata.Gap{Series: marketdata.Series{InstrumentID: in.ID, TF: marketdata.TF1m}, Range: overlap, Status: marketdata.GapBackfilled}); err != nil {
		t.Fatal(err)
	}
	r.expectSeries(t, "ema", 50, all, all[1000:])
}

func TestOlderRangesAreReplayedFromWarmUpAndSettleBarsLoadedFromTheSource(t *testing.T) {
	all := walk(5, 1000)
	src := &source{bars: all}
	r := newRig(t, nil, src)
	from, to := all[800].T, all[849].T+1
	const start = 800 - 14 - 373 // RSI 14's warm-up and settle period
	page, outs, _, err := r.cache.Series(t.Context(), in, marketdata.TF1m, marketdata.Raw, "rsi", map[string]any{"length": 14}, marketdata.Range{From: from, To: to}, 1000)
	bars := page.Candles
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 50 || bars[0].T != from {
		t.Fatalf("got %d bars from %d", len(bars), bars[0].T)
	}
	want := replay(t, "rsi", 14, all[start:850])[800-start:]
	for i := range outs {
		if !same(outs[i], want[i]) {
			t.Fatalf("bar %d: got %v, want %v", i, outs[i][0], want[i][0])
		}
	}
	if !src.asked(all[start].T) || src.asked(all[start-1].T) {
		t.Error("the warm-up and settle bars were not loaded from the source, or more were")
	}

	// Near the start of the source's history the warm-up is short, so the
	// values that would need older bars are NaN.
	_, outs, _, err = r.cache.Series(t.Context(), in, marketdata.TF1m, marketdata.Raw, "rsi", map[string]any{"length": 14}, marketdata.Range{From: all[5].T, To: all[30].T}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for i, o := range outs {
		if math.IsNaN(o[0]) != (i+5 < 14) {
			t.Fatalf("bar %d: got %v", i+5, o[0])
		}
	}
}

func TestAnIdleSeriesIsEvictedAfterTenMinutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, walk(6, 50), nil)
		a := r.acquire("sma", map[string]any{"length": 5})
		b := r.acquire("sma", map[string]any{"source": "close", "length": 5.0})
		if n, _ := r.cache.Users(a.Key()); a.Key() != b.Key() || n != 2 {
			t.Fatalf("two users of one series: keys %v %v, users %d", a.Key(), b.Key(), n)
		}
		a.Release()
		a.Release()
		b.Release()
		time.Sleep(cache.IdleTimeout - time.Second)
		c := r.acquire("sma", map[string]any{"length": 5})
		c.Release()
		time.Sleep(cache.IdleTimeout - time.Second)
		synctest.Wait()
		if n, live := r.cache.Users(a.Key()); n != 0 || !live {
			t.Fatalf("users %d, live %v, want 0 and still live", n, live)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if _, live := r.cache.Users(a.Key()); live {
			t.Fatal("the idle series was not evicted")
		}
	})
}

func TestRawAndSplitAdjustedSeriesAreKeptApart_FRDATA12(t *testing.T) {
	all := walk(9, 1500)
	r := newRig(t, all[:1499], nil)
	// The day after t0 starts at bar 1440.
	exDate := time.UnixMilli(t0).AddDate(0, 0, 1).Format(time.DateOnly)
	split := func(ratio float64) []marketdata.Candle {
		out := slices.Clone(all)
		for i := range 1440 {
			b := &out[i]
			b.O, b.H, b.L, b.C, b.V = b.O/ratio, b.H/ratio, b.L/ratio, b.C/ratio, b.V*ratio
		}
		return out
	}
	if err := r.adjuster.Replace(t.Context(), in, []marketdata.CorporateAction{{ExDate: exDate, Kind: marketdata.Split, Value: 2}}); err != nil {
		t.Fatal(err)
	}
	raw := r.acquire("sma", map[string]any{"length": 100})
	adjusted, err := r.cache.Acquire(t.Context(), in, marketdata.TF1m, marketdata.SplitAdjusted, "sma", map[string]any{"length": 100})
	if err != nil {
		t.Fatal(err)
	}
	defer adjusted.Release()
	if raw.Key() == adjusted.Key() {
		t.Fatalf("raw and adjusted series share the key %v", raw.Key())
	}
	last := update(all[1498], true)
	for h, bars := range map[*cache.Handle][]marketdata.Candle{raw: all[:1499], adjusted: split(2)[:1499]} {
		if got, ok := h.Value(t.Context(), last); !ok || !same(got, fresh(t, "sma", 100, bars, nil)) {
			t.Errorf("%v: got %v, want %v", h.Key(), got[0], fresh(t, "sma", 100, bars, nil)[0])
		}
	}

	// New actions make the adjusted series load again; the raw one carries on.
	if err := r.adjuster.Replace(t.Context(), in, []marketdata.CorporateAction{{ExDate: exDate, Kind: marketdata.Split, Value: 4}}); err != nil {
		t.Fatal(err)
	}
	r.store.upsert(all[1499])
	next := r.publish(update(all[1499], true))
	for h, bars := range map[*cache.Handle][]marketdata.Candle{raw: all, adjusted: split(4)} {
		if got, ok := h.Value(t.Context(), next); !ok || !same(got, fresh(t, "sma", 100, bars, nil)) {
			t.Errorf("%v after the change: got %v, want %v", h.Key(), got[0], fresh(t, "sma", 100, bars, nil)[0])
		}
	}
}

// batching is the built-ins, each closing bars in runs as a script in a
// worker does, and failing as the worker's dying would when told to.
type batching struct {
	news atomic.Int64
	fail atomic.Bool
}

func (c *batching) Lookup(_ context.Context, id string) (indicator.Descriptor, bool) {
	return indicator.Builtins.Lookup(id)
}

func (c *batching) New(d indicator.Descriptor, p indicator.Params) (indicator.Indicator, error) {
	ind, err := indicator.Builtins.New(d.ID, p)
	c.news.Add(1)
	return &batched{Indicator: ind, c: c}, err //nolint:wrapcheck // as the registry's
}

type batched struct {
	indicator.Indicator
	c      *batching
	failed bool
}

func (b *batched) CloseAll(bars []marketdata.Candle) []indicator.Output {
	outs := make([]indicator.Output, len(bars))
	for i, bar := range bars {
		outs[i] = b.Close(bar)
	}
	return outs
}

func (b *batched) Failed() error {
	if b.c.fail.CompareAndSwap(true, false) {
		b.failed = true
	}
	if b.failed {
		return errors.New("the worker stopped")
	}
	return nil
}

func TestASeriesWhoseIndicatorFailedIsComputedAgain(t *testing.T) {
	all := walk(1, 300)
	r := newRig(t, all[:290], nil)
	h := r.acquire("sma", map[string]any{"length": 20})
	if _, ok := h.Value(t.Context(), update(all[289], true)); !ok {
		t.Fatal("the series did not load")
	}
	r.store.upsert(all[290:]...)
	for i, b := range all[290:] {
		if i == 5 {
			r.catalog.fail.Store(true)
		}
		if got, ok := h.Value(t.Context(), r.publish(update(b, true))); !ok || !same(got, fresh(t, "sma", 20, all[:indexOf(all, b.T)+1], nil)) {
			t.Fatalf("closed bar %d: got %v %v", b.T, got[0], ok)
		}
	}
	if n := r.catalog.news.Load(); n != 2 {
		t.Errorf("the series made %d instances, want 2", n)
	}
	r.expectSeries(t, "sma", 20, all, all)
}

func TestAcquireRejectsUnknownIndicatorsAndBadParams(t *testing.T) {
	r := newRig(t, nil, nil)
	if _, err := r.cache.Acquire(t.Context(), in, marketdata.TF1m, marketdata.Raw, "nope", nil); err == nil {
		t.Error("an unknown indicator was accepted")
	}
	_, err := r.cache.Acquire(t.Context(), in, marketdata.TF1m, marketdata.Raw, "sma", map[string]any{"length": 0})
	var pe *indicator.ParamError
	if !errors.As(err, &pe) || pe.Param != "length" {
		t.Errorf("Acquire = %v, want a ParamError for length", err)
	}
}

type rig struct {
	cache    *cache.Cache
	catalog  *batching
	adjuster *marketdata.Adjuster
	store    *memStore
	candles  *bus.Hub[marketdata.CandleUpdate]
	gaps     *bus.Hub[marketdata.Gap]
	events   *bus.Hub[cache.Event]
	t        *testing.T
}

func newRig(t *testing.T, stored []marketdata.Candle, src *source) *rig {
	t.Helper()
	r := &rig{store: &memStore{}, candles: bus.New[marketdata.CandleUpdate](), gaps: bus.New[marketdata.Gap](), events: bus.New[cache.Event](), t: t}
	r.store.upsert(stored...)
	connectors := marketdata.ConnectorMap{}
	if src != nil {
		connectors[in.Source] = src
	}
	// The clock is past every bar, so all of them have closed.
	clk := clock.NewFake(time.UnixMilli(t0).Add(30 * 24 * time.Hour))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r.adjuster = marketdata.NewAdjuster(r.store, r.store, connectors, clk, log)
	history := marketdata.NewHistory(r.store, r.store, clk, connectors, marketdata.WithAdjuster(r.adjuster))
	r.catalog = &batching{}
	r.cache = cache.New(r.catalog, r.store, history, r.candles, r.gaps, r.events, log)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = r.cache.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return r
}

func (r *rig) acquire(id string, params map[string]any) *cache.Handle {
	r.t.Helper()
	h, err := r.cache.Acquire(r.t.Context(), in, marketdata.TF1m, marketdata.Raw, id, params)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(h.Release)
	return h
}

func (r *rig) publish(u marketdata.CandleUpdate) marketdata.CandleUpdate {
	topic := marketdata.CandleTopic(in.ID, marketdata.TF1m)
	if u.Closed {
		r.candles.Publish(topic, u)
	} else {
		r.candles.PublishConflatable(topic, u)
	}
	return u
}

// expectSeries checks the cache's outputs for bars against a fresh replay of
// all, bit for bit.
func (r *rig) expectSeries(t *testing.T, id string, length int, all, bars []marketdata.Candle) {
	t.Helper()
	page, outs, _, err := r.cache.Series(t.Context(), in, marketdata.TF1m, marketdata.Raw, id, map[string]any{"length": length},
		marketdata.Range{From: bars[0].T, To: bars[len(bars)-1].T + 1}, len(bars))
	if err != nil {
		t.Fatal(err)
	}
	want := replay(t, id, length, all)
	off := indexOf(all, bars[0].T)
	got := page.Candles
	if len(got) != len(bars) {
		t.Fatalf("got %d bars, want %d", len(got), len(bars))
	}
	for i := range outs {
		if !same(outs[i], want[off+i]) {
			t.Fatalf("bar %d (%d): got %v, a fresh replay %v", off+i, got[i].T, outs[i][0], want[off+i][0])
		}
	}
}

func replay(t *testing.T, id string, length int, bars []marketdata.Candle) []indicator.Output {
	t.Helper()
	ind, err := indicator.Builtins.New(id, map[string]any{"length": length})
	if err != nil {
		t.Fatal(err)
	}
	outs := make([]indicator.Output, len(bars))
	for i, b := range bars {
		outs[i] = ind.Close(b)
	}
	return outs
}

// fresh replays closed and returns the output of forming, or of the last
// closed bar if forming is nil.
func fresh(t *testing.T, id string, length int, closed []marketdata.Candle, forming *marketdata.CandleUpdate) indicator.Output {
	t.Helper()
	outs := replay(t, id, length, closed)
	if forming == nil {
		return outs[len(outs)-1]
	}
	ind, _ := indicator.Builtins.New(id, map[string]any{"length": length})
	for _, b := range closed {
		ind.Close(b)
	}
	return ind.Update(marketdata.Candle{T: forming.T, O: forming.O, H: forming.H, L: forming.L, C: forming.C, V: forming.V})
}

func same(a, b indicator.Output) bool {
	for i := range a {
		if math.Float64bits(a[i]) != math.Float64bits(b[i]) {
			return false
		}
	}
	return true
}

func indexOf(bars []marketdata.Candle, t int64) int {
	i, _ := slices.BinarySearchFunc(bars, t, func(b marketdata.Candle, t int64) int { return cmp.Compare(b.T, t) })
	return i
}

func update(b marketdata.Candle, closed bool) marketdata.CandleUpdate {
	return marketdata.CandleUpdate{
		InstrumentID: in.ID, Sub: marketdata.StreamSub{Symbol: in.Symbol, TF: marketdata.TF1m},
		T: b.T, O: b.O, H: b.H, L: b.L, C: b.C, V: b.V, Closed: closed, Rev: b.Rev,
	}
}

// walk returns n one-minute bars of a seeded random walk.
func walk(seed uint64, n int) []marketdata.Candle {
	rnd := rand.New(rand.NewPCG(seed, 0)) //nolint:gosec // a reproducible walk, not a secret
	p := 100.0
	bars := make([]marketdata.Candle, n)
	for i := range bars {
		o := p
		p *= 1 + 0.002*rnd.NormFloat64()
		bars[i] = marketdata.Candle{
			InstrumentID: in.ID, TF: marketdata.TF1m, T: t0 + int64(i)*minute,
			O: o, C: p, H: max(o, p) * 1.001, L: min(o, p) * 0.999, V: 1 + rnd.Float64(),
		}
	}
	return bars
}

type memStore struct {
	mu       sync.Mutex
	candles  map[int64]marketdata.Candle
	coverage []marketdata.Range
	gaps     []marketdata.Gap // unrecoverable
	actions  []marketdata.CorporateAction
}

func (m *memStore) CorporateActions(context.Context, int32) ([]marketdata.CorporateAction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.actions), nil
}

func (m *memStore) ReplaceCorporateActions(_ context.Context, _ int32, as []marketdata.CorporateAction) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.actions = slices.Clone(as)
	return nil
}

func (m *memStore) upsert(cs ...marketdata.Candle) { _ = m.UpsertCandles(context.Background(), cs) }

func (m *memStore) UpsertCandles(_ context.Context, cs []marketdata.Candle) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.candles == nil {
		m.candles = map[int64]marketdata.Candle{}
	}
	for _, c := range cs {
		if old, ok := m.candles[c.T]; !ok || c.Rev >= old.Rev {
			m.candles[c.T] = c
		}
	}
	return nil
}

func (m *memStore) Candles(_ context.Context, r marketdata.CandleRange) ([]marketdata.Candle, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []marketdata.Candle
	for _, c := range m.candles {
		if c.T >= r.From && c.T < r.To {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b marketdata.Candle) int { return cmp.Compare(a.T, b.T) })
	return out[max(0, len(out)-r.Limit):], nil
}

func (m *memStore) LastCandleT(context.Context, int32, marketdata.Timeframe) (int64, error) {
	return 0, nil
}

func (m *memStore) Coverage(_ context.Context, _ marketdata.Series, r marketdata.Range) ([]marketdata.Range, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []marketdata.Range
	for _, c := range m.coverage {
		if c.From < r.To && c.To > r.From {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memStore) AddCoverage(_ context.Context, _ marketdata.Series, r marketdata.Range) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.coverage = append(m.coverage, r)
	slices.SortFunc(m.coverage, func(a, b marketdata.Range) int { return cmp.Compare(a.From, b.From) })
	merged := m.coverage[:1]
	for _, c := range m.coverage[1:] {
		if last := &merged[len(merged)-1]; c.From <= last.To {
			last.To = max(last.To, c.To)
		} else {
			merged = append(merged, c)
		}
	}
	m.coverage = merged
	return nil
}

// source is a connector whose history is bars.
type source struct {
	bars  []marketdata.Candle
	depth int // the bars the source keeps, or 0 for all
	mu    sync.Mutex
	reqs  []marketdata.HistoryRequest
}

func (s *source) Info() marketdata.ConnectorInfo {
	return marketdata.ConnectorInfo{ID: "src", Limits: marketdata.Limits{HistoryDepth: s.depth}}
}

func (s *source) Instruments(context.Context) ([]marketdata.Instrument, error) { return nil, nil }

func (s *source) History(_ context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, req)
	s.mu.Unlock()
	var out []marketdata.Candle
	for _, b := range s.bars {
		if b.T >= req.From && b.T < req.To {
			b.InstrumentID = 0
			out = append(out, b)
		}
	}
	return out, nil
}

func (s *source) Stream(context.Context, []marketdata.StreamSub, <-chan []marketdata.StreamSub, marketdata.StreamSink) error {
	return nil
}

// asked reports whether the source was asked for the bar at t.
func (s *source) asked(t int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.reqs, func(r marketdata.HistoryRequest) bool { return r.From <= t && t < r.To })
}

// Every way the cache computes a bar's outputs (from the ring, or by replay for
// a page of history) agrees, within the reference tolerance of 06-indicators
// §6, with a computation from the first bar.
func TestRecursiveIndicatorsAgreeWhereverTheComputationStarts(t *testing.T) {
	all := joinedDataset(t, "normal")
	for _, tt := range []struct {
		id         string
		params     map[string]any
		fixedRange bool
	}{
		{"ema", map[string]any{"length": 50}, false},
		{"rsi", map[string]any{"length": 14}, true},
		{"dema", map[string]any{"length": 50}, false},
		{"tema", map[string]any{"length": 50}, false},
		{"atr", map[string]any{"length": 14}, false},
		{"keltner", nil, false},
	} {
		t.Run(tt.id, func(t *testing.T) {
			r := newRig(t, all, nil)
			h := r.acquire(tt.id, tt.params)
			if _, ok := h.Value(t.Context(), update(all[len(all)-1], true)); !ok {
				t.Fatal("the series did not load")
			}
			d := h.Descriptor()
			p, _ := d.Resolve(tt.params)
			lead := d.WarmUp(p) + d.Settle(p)
			ringStart := len(all) - cache.RingSize - lead
			ind, err := indicator.Builtins.New(tt.id, tt.params)
			if err != nil {
				t.Fatal(err)
			}
			from0 := make([]indicator.Output, len(all))
			for i, b := range all {
				from0[i] = ind.Close(b)
			}
			// page returns the newest limit bars before bar to, as a chart
			// paging back through history asks for them.
			page := func(to, limit int) {
				t.Helper()
				got, outs, _, err := r.cache.Series(t.Context(), in, marketdata.TF1m, marketdata.Raw, tt.id, tt.params,
					marketdata.Range{From: 0, To: all[to].T}, limit)
				if err != nil || len(got.Candles) != limit {
					t.Fatalf("page before bar %d: %d bars, %v", to, len(got.Candles), err)
				}
				for k, o := range outs {
					i := to - limit + k
					scale := math.Abs(all[i].C)
					if tt.fixedRange {
						scale = 1
					}
					for j := range d.Outputs {
						got, want := o[j], from0[i][j]
						if math.IsNaN(got) != math.IsNaN(want) || math.Abs(got-want) > 1e-9*max(scale, math.Abs(want)) {
							t.Fatalf("page of %d before bar %d: bar %d output %d is %.17g, from bar 0 %.17g", limit, to, i, j, got, want)
						}
					}
				}
			}
			page(200, 200)  // from the first bar
			page(3000, 500) // two pages meeting at bar 3000
			page(3500, 500)
			page(ringStart+lead+100, lead+100) // from the ring's first bar, through its settle period and past it
			page(len(all)-1, cache.RingSize-1) // the newest bars, all in the ring
		})
	}
}

// joinedDataset returns two copies of an indicator dataset, the second moved
// on in time and scaled to open at the first's last close, as one series
// longer than a ring.
func joinedDataset(t *testing.T, name string) []marketdata.Candle {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "indicators", "datasets", name+".csv")) //nolint:gosec // a fixture path
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")[1:]
	first := make([]marketdata.Candle, 0, len(lines))
	for _, line := range lines {
		var c marketdata.Candle
		if _, err := fmt.Sscanf(strings.ReplaceAll(line, ",", " "), "%d %g %g %g %g %g", &c.T, &c.O, &c.H, &c.L, &c.C, &c.V); err != nil {
			t.Fatal(err)
		}
		c.InstrumentID, c.TF = in.ID, marketdata.TF1m
		first = append(first, c)
	}
	last := first[len(first)-1]
	k := last.C / first[0].O
	all := slices.Clone(first)
	for _, c := range first {
		c.T += last.T + minute - first[0].T
		c.O, c.H, c.L, c.C = c.O*k, c.H*k, c.L*k, c.C*k
		all = append(all, c)
	}
	return all
}

func (m *memStore) AddGap(_ context.Context, g marketdata.Gap) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gaps = append(m.gaps, g)
	return nil
}

func (m *memStore) UnrecoverableGaps(_ context.Context, _ marketdata.Series, r marketdata.Range) ([]marketdata.Gap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []marketdata.Gap
	for _, g := range m.gaps {
		if g.From < r.To && g.To > r.From {
			out = append(out, g)
		}
	}
	return out, nil
}

func (m *memStore) OpenGaps(context.Context, marketdata.Series) ([]marketdata.Gap, error) {
	return nil, nil
}

func (m *memStore) PendingGaps(context.Context) ([]marketdata.Gap, error) {
	return nil, nil
}

func (m *memStore) SetGapStatus(context.Context, id.ID, marketdata.GapStatus, int64) error {
	return nil
}

func TestIndicatorsStartOverAfterAnUnrecoverableGap(t *testing.T) {
	all := walk(1, 300)
	stored := slices.Concat(all[:150], all[160:]) // 150 to 159 are gone from the source
	gap := marketdata.Gap{
		Series: marketdata.Series{InstrumentID: in.ID, TF: marketdata.TF1m},
		Range:  marketdata.Range{From: all[150].T, To: all[160].T}, Reason: marketdata.GapSourceMissing, Status: marketdata.GapUnrecoverable,
	}
	// No SMA value after the gap uses a bar before it.
	want := slices.Concat(replay(t, "sma", 20, stored[:150]), replay(t, "sma", 20, stored[150:]))
	if !math.IsNaN(want[150+18][0]) || math.IsNaN(want[150+19][0]) {
		t.Fatal("the SMA after the gap does not warm up again")
	}
	check := func(t *testing.T, r *rig, from int) {
		t.Helper()
		page, outs, _, err := r.cache.Series(t.Context(), in, marketdata.TF1m, marketdata.Raw, "sma", map[string]any{"length": 20},
			marketdata.Range{From: stored[from].T, To: math.MaxInt64}, len(stored))
		if err != nil || len(page.Candles) != len(stored)-from {
			t.Fatalf("Series from %d = %d bars, %v", from, len(page.Candles), err)
		}
		for i := range outs {
			if !same(outs[i], want[from+i]) {
				t.Fatalf("bar %d: got %v, want %v", page.Candles[i].T, outs[i][0], want[from+i][0])
			}
		}
	}

	t.Run("loaded with the gap", func(t *testing.T) {
		r := newRig(t, stored, nil)
		_ = r.store.AddGap(t.Context(), gap)
		check(t, r, 0) // replayed
		r.acquire("sma", map[string]any{"length": 20})
		check(t, r, 100) // from the live series
	})

	t.Run("told of the gap after loading", func(t *testing.T) {
		r := newRig(t, stored, nil)
		h := r.acquire("sma", map[string]any{"length": 20})
		if _, ok := h.Value(t.Context(), r.publish(update(all[299], true))); !ok {
			t.Fatal("the series did not load")
		}
		_ = r.store.AddGap(t.Context(), gap)
		if err := h.Backfilled(t.Context(), gap); err != nil {
			t.Fatal(err)
		}
		check(t, r, 100)
	})
}

func TestAnAnchoredRangeIsReplayedFromTheStartOfItsPeriod(t *testing.T) {
	all := walk(6, 3000) // from 2026-01-01 00:00, a minute apart
	src := &source{bars: all}
	r := newRig(t, nil, src)
	const day = 1440 // the first bar of 2 January
	params := map[string]any{"anchor": "session", "source": "close"}
	_, outs, _, err := r.cache.Series(t.Context(), in, marketdata.TF1m, marketdata.Raw, "vwap", params, marketdata.Range{From: all[2000].T, To: all[2050].T}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	ind, _ := indicator.Builtins.New("vwap", params)
	want := make([]indicator.Output, 0, 2050-day)
	for _, b := range all[day:2050] {
		want = append(want, ind.Close(b))
	}
	for i := range outs {
		if !same(outs[i], want[2000-day+i]) {
			t.Fatalf("bar %d: got %v, want %v", 2000+i, outs[i][0], want[2000-day+i][0])
		}
	}
	if !src.asked(all[day].T) || src.asked(all[day-1].T) {
		t.Error("the bars from the session's start were not loaded from the source, or older ones were")
	}
}

func TestLoadingAnOlderPageChangesNoValueShown(t *testing.T) {
	all := walk(7, 6000) // from 2026-01-01 00:00, a minute apart
	r := newRig(t, all, nil)
	params := map[string]any{"anchor": "session"}
	series := func(from, to int) []indicator.Output {
		t.Helper()
		_, outs, _, err := r.cache.Series(t.Context(), in, marketdata.TF1m, marketdata.Raw, "obv", params, marketdata.Range{From: all[from].T, To: all[to].T}, 6000)
		if err != nil {
			t.Fatal(err)
		}
		return outs
	}
	expect := func(what string, from int, got, want []indicator.Output) {
		t.Helper()
		for i := range got {
			if !same(got[i], want[from+i]) {
				t.Fatalf("bar %d: %v %s, %v from bar 0", from+i, got[i][0], what, want[from+i][0])
			}
		}
	}
	want := series(0, 5999)
	// A page, then the page below it, reaching back into the day before.
	expect("shown", 5500, series(5500, 5999), want)
	expect("on the older page", 4000, series(4000, 5500), want)
	// And from a live series, whose newest RingSize bars start in the middle
	// of 1 January.
	r.acquire("obv", params)
	expect("live", 5500, series(5500, 5999), want)
	expect("live, in the day its bars start in", 1100, series(1100, 1400), want)
}

func TestAnAnchoredSeriesServesThePeriodItsSourceDepthStartsIn(t *testing.T) {
	now := t0 + 30*24*60*minute // newRig's clock
	all := walk(8, 3000)
	for i := range all {
		all[i].T += now - minute - all[len(all)-1].T
	}
	const depth = 720 // Kraken's, which starts on a Saturday here, in the week of Monday 26 January
	src := &source{bars: all, depth: depth}
	r := newRig(t, nil, src)
	h := r.acquire("obv", nil)
	if _, ok := h.Value(t.Context(), update(all[len(all)-1], true)); !ok {
		t.Fatal("the series did not load")
	}
	kept := all[len(all)-depth+1:] // the forming bar is one of the depth bars
	// The first 100 bars leave the store, so a replay from it would differ.
	r.store.mu.Lock()
	for _, b := range kept[:100] {
		delete(r.store.candles, b.T)
	}
	r.store.mu.Unlock()
	_, outs, _, err := r.cache.Series(t.Context(), in, marketdata.TF1m, marketdata.Raw, "obv", nil, marketdata.Range{From: kept[200].T, To: kept[300].T}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	ind, _ := indicator.Builtins.New("obv", nil)
	want := make([]indicator.Output, 0, 300)
	for _, b := range kept[:300] {
		want = append(want, ind.Close(b))
	}
	if len(outs) != 100 {
		t.Fatalf("got %d bars, want 100", len(outs))
	}
	for i := range outs {
		if !same(outs[i], want[200+i]) {
			t.Fatalf("bar %d of the source's: got %v, want %v, from its first", 200+i, outs[i][0], want[200+i][0])
		}
	}
}
