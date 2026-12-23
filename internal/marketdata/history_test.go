// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

const (
	minute = int64(60_000)
	listT  = int64(1_767_225_600_000) // the source's first bar
)

var (
	aaa = marketdata.Instrument{ID: 1, Source: "src", Symbol: "AAA", Status: marketdata.StatusActive}
	// 1000 bars after the first one, 30 s into a forming bar.
	now = time.UnixMilli(listT + 1000*minute + 30_000)
	all = marketdata.Range{From: 0, To: math.MaxInt64}
)

// source is a series from listT up to the forming bar, with a trade each
// minute, or each every minutes, recording requests.
type source struct {
	mu       sync.Mutex
	requests []marketdata.Range
	tfs      []marketdata.Timeframe // of requests
	fail     error
	block    chan struct{}
	quiet    []int64 // minutes without trades, which the source leaves out
	every    int64
	now      time.Time // the clock's time, if not now
}

func (s *source) connector() *stubConnector {
	return &stubConnector{history: func(_ context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
		if s.block != nil {
			<-s.block
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requests = append(s.requests, marketdata.Range{From: req.From, To: req.To})
		s.tfs = append(s.tfs, req.TF)
		if s.fail != nil {
			return nil, s.fail
		}
		length := 1440 * minute // 1D, the only longer timeframe asked for
		if d, ok := marketdata.BarLength(req.TF); ok {
			length = d.Milliseconds()
		}
		end, every := now.UnixMilli(), max(s.every, 1)
		if !s.now.IsZero() {
			end = s.now.UnixMilli()
		}
		var out []marketdata.Candle
		for m := int64(0); listT+m*minute < end; m += every {
			t := listT + m*minute
			open := t - t%length
			if slices.Contains(s.quiet, m) || open < req.From || open+length > end || len(out) > 0 && out[len(out)-1].T == open {
				continue
			}
			if open >= req.To {
				break
			}
			out = append(out, marketdata.Candle{TF: req.TF, T: open, O: 1, H: 1, L: 1, C: 1})
		}
		return out, nil
	}}
}

func newHistory(store *memStore, src *source) *marketdata.History {
	return marketdata.NewHistory(store, store, clock.NewFake(now), map[string]marketdata.Connector{"src": src.connector()})
}

// bars returns the bars of a page.
func bars(p marketdata.Page, err error) ([]marketdata.Candle, error) { return p.Candles, err }

func times(cs []marketdata.Candle) []int64 {
	out := make([]int64, len(cs))
	for i, c := range cs {
		out[i] = (c.T - listT) / minute
	}
	return out
}

func span(from, to int64) []int64 {
	var out []int64
	for i := from; i <= to; i++ {
		out = append(out, i)
	}
	return out
}

func TestHistoryFetchesWhatTheStoreLacksOnceAndUpToTheLastClosedBar(t *testing.T) {
	store, src := newMemStore(), &source{}
	h := newHistory(store, src)

	for range 2 {
		got, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10))
		if err != nil {
			t.Fatal(err)
		}
		// Bar 1000 is forming; 990 to 999 have closed.
		if diff := cmp.Diff(span(990, 999), times(got)); diff != "" {
			t.Errorf("bars (-want +got):\n%s", diff)
		}
	}
	end := listT + 1000*minute // the forming bar's open time
	if diff := cmp.Diff([]marketdata.Range{{From: end - 10*minute, To: end}}, src.requests); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}

	// A longer page fetches only the older part.
	got, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, all, 15))
	if err != nil || len(got) != 15 {
		t.Fatalf("Candles = %d bars, %v", len(got), err)
	}
	if want := (marketdata.Range{From: end - 15*minute, To: end - 10*minute}); src.requests[1] != want || len(src.requests) != 2 {
		t.Errorf("requests = %+v, want a second one for %+v", src.requests, want)
	}
}

func TestHistoryRecordsAPeriodWithoutBarsAsCovered(t *testing.T) {
	store, src := newMemStore(), &source{}
	h := newHistory(store, src)
	before := marketdata.Range{From: listT - 100*minute, To: listT + 5*minute}
	for range 2 {
		got, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, before, 1000))
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(span(0, 4), times(got)); diff != "" {
			t.Errorf("bars (-want +got):\n%s", diff)
		}
	}
	if len(src.requests) != 1 {
		t.Errorf("sent %d requests, want 1: the empty period before the first bar is covered", len(src.requests))
	}
}

func TestHistoryFetchesFurtherBackWhenASourceLeavesOutBars(t *testing.T) {
	store, src := newMemStore(), &source{quiet: []int64{995}}
	h := newHistory(store, src)
	got, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(slices.Concat(span(989, 994), span(996, 999)), times(got)); diff != "" {
		t.Errorf("bars (-want +got):\n%s", diff)
	}
	end := listT + 1000*minute
	if diff := cmp.Diff([]marketdata.Range{{From: end - 10*minute, To: end}, {From: end - 20*minute, To: end - 10*minute}}, src.requests); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

func TestHistoryReportsCompleteAtARecentlyListedPairsFirstBar(t *testing.T) {
	src := &source{}
	p, err := newHistory(newMemStore(), src).Candles(t.Context(), aaa, marketdata.TF1m, all, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Complete || len(p.Candles) != 1000 || p.Candles[0].T != listT {
		t.Errorf("page = %d bars from %d, complete %v; want the source's 1000 from %d, complete", len(p.Candles), p.Candles[0].T, p.Complete, listT)
	}
	// Before the first bar, a window and the daily bars before it are empty.
	end := listT + 1000*minute
	if diff := cmp.Diff([]marketdata.Range{
		{From: end - 2000*minute, To: end}, {From: end - 4000*minute, To: end - 2000*minute}, {From: end - 4000*minute - 1000*1440*minute, To: end - 4000*minute},
	}, src.requests); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

func TestHistoryScrollsBackThroughAPairThatTradesRarely(t *testing.T) {
	src := &source{every: 3000, now: time.UnixMilli(listT + 100*1440*minute + 30_000)}
	h := marketdata.NewHistory(newMemStore(), newMemStore(), clock.NewFake(src.now), map[string]marketdata.Connector{"src": src.connector()})
	var got []int64
	to := int64(math.MaxInt64)
	for call := 0; ; call++ {
		if call == 100 {
			t.Fatalf("100 pages back, at bar %d", got[0])
		}
		src.requests, src.tfs = nil, nil
		p, err := h.Candles(t.Context(), aaa, marketdata.TF1m, marketdata.Range{To: to}, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(src.requests) > 3 {
			t.Fatalf("page %d asked the source %d times: %+v", call, len(src.requests), src.requests)
		}
		for i, r := range src.requests {
			if src.tfs[i] == marketdata.TF1m && r.To-r.From > (1440+10)*minute {
				t.Fatalf("page %d asked for %d minutes, more than a day and a page", call, (r.To-r.From)/minute)
			}
		}
		got = append(times(p.Candles), got...)
		if p.Complete {
			break
		}
		to = p.Before
		if len(p.Candles) == 10 {
			to = p.Candles[0].T
		}
	}
	var want []int64
	for m := int64(0); m < 100*1440; m += 3000 {
		want = append(want, m)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("bars (-want +got):\n%s", diff)
	}
}

func TestHistoryAsksTheSourceOnceForConcurrentRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{block: make(chan struct{})}
		h := newHistory(store, src)
		var wg sync.WaitGroup
		results := make([][]marketdata.Candle, 3)
		for i := range results {
			wg.Go(func() {
				got, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10))
				if err != nil {
					t.Error(err)
				}
				results[i] = got
			})
		}
		synctest.Wait()
		close(src.block)
		wg.Wait()
		if len(src.requests) != 1 {
			t.Errorf("sent %d requests for three identical loads, want 1", len(src.requests))
		}
		for _, got := range results {
			if !slices.Equal(times(got), span(990, 999)) {
				t.Errorf("a waiting caller got bars %v", times(got))
			}
		}
	})
}

func TestHistoryReportsASourceFailureAndRetriesLater(t *testing.T) {
	store, src := newMemStore(), &source{fail: errors.New("HTTP 502")}
	h := newHistory(store, src)
	_, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10)
	var se *marketdata.SourceError
	if !errors.As(err, &se) || se.Source != "src" {
		t.Fatalf("Candles = %v, want a SourceError for src", err)
	}
	src.fail = nil
	if got, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10)); err != nil || len(got) != 10 {
		t.Fatalf("Candles after the source recovers = %d bars, %v", len(got), err)
	}
	if len(src.requests) != 2 {
		t.Errorf("sent %d requests, want 2: a failed range is not covered", len(src.requests))
	}
}

func TestHistoryServesTheStoreForASourceWithoutAConnector(t *testing.T) {
	store := newMemStore()
	_ = store.UpsertCandles(t.Context(), []marketdata.Candle{{InstrumentID: 1, TF: marketdata.TF1m, T: listT, O: 1, H: 1, L: 1, C: 1}})
	h := marketdata.NewHistory(store, store, clock.NewFake(now), nil)
	got, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10))
	if err != nil || !slices.Equal(times(got), []int64{0}) {
		t.Errorf("Candles = %v, %v; want the stored bar", times(got), err)
	}
}

func TestHistoryAsksOnceForLoadsOfASeriesMomentsApart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{block: make(chan struct{})}
		// The bubble's clock, moved so the source's bars are in the past.
		h := marketdata.NewHistory(store, store, offsetClock(time.Until(now)), map[string]marketdata.Connector{"src": src.connector()})
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				if _, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10); err != nil {
					t.Error(err)
				}
			})
			time.Sleep(3 * time.Millisecond)
		}
		synctest.Wait()
		close(src.block)
		wg.Wait()
		if len(src.requests) != 1 {
			t.Errorf("sent %d requests for two loads 3 ms apart, want 1", len(src.requests))
		}
	})
}

type offsetClock time.Duration

func (o offsetClock) Now() time.Time { return time.Now().Add(time.Duration(o)) }

func TestHistoryFetchesABarAsSoonAsItsCalendarPeriodEnds(t *testing.T) {
	day := func(y int, m time.Month, d int) int64 { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).UnixMilli() }
	at := time.Date(2026, 3, 2, 0, 0, 30, 0, time.UTC) // a Monday, 30 s in
	for _, tt := range []struct {
		tf   marketdata.Timeframe
		want marketdata.Range // three bars, ending at the forming bar's open
	}{
		{marketdata.TF1D, marketdata.Range{From: day(2026, 2, 27), To: day(2026, 3, 2)}},
		{marketdata.TF1W, marketdata.Range{From: day(2026, 2, 9), To: day(2026, 3, 2)}},
		{marketdata.TF1M, marketdata.Range{From: day(2025, 12, 1), To: day(2026, 3, 1)}},
	} {
		var got []marketdata.Range
		c := &stubConnector{history: func(_ context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
			got = append(got, marketdata.Range{From: req.From, To: req.To})
			return nil, nil
		}}
		store := newMemStore()
		h := marketdata.NewHistory(store, store, clock.NewFake(at), map[string]marketdata.Connector{"src": c})
		if _, err := h.Candles(t.Context(), aaa, tt.tf, all, 3); err != nil {
			t.Fatal(err)
		}
		// The source has no bars, so a probe for older daily bars follows.
		if len(got) == 0 || got[0] != tt.want {
			t.Errorf("%v requests = %+v, want %+v first", tt.tf, got, tt.want)
		}
	}
}

func TestHistoryLoadThatWaitedStillFetchesWhatItsWindowLacks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{block: make(chan struct{})}
		h := newHistory(store, src)
		var wg sync.WaitGroup
		got := make([]int, 2)
		for i, limit := range []int{10, 20} {
			wg.Go(func() {
				cs, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, all, limit))
				if err != nil {
					t.Error(err)
				}
				got[i] = len(cs)
			})
			synctest.Wait()
		}
		close(src.block)
		wg.Wait()
		if !slices.Equal(got, []int{10, 20}) || len(src.requests) != 2 {
			t.Errorf("got %v bars with %d requests, want [10 20] with 2: the second asks only for the older part", got, len(src.requests))
		}
	})
}

func TestHistoryFetchesAHoleBetweenCoveredAndLiveBars(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{}
		h := newHistory(store, src)
		// An earlier load covers bars 971 to 980.
		if _, err := h.Candles(t.Context(), aaa, marketdata.TF1m, marketdata.Range{From: 0, To: listT + 981*minute}, 10); err != nil {
			t.Fatal(err)
		}
		// The stream then stores 990 to 999 through the persister, after
		// missing 981 to 989.
		hub := bus.New[marketdata.CandleUpdate]()
		p := marketdata.NewPersister(store, hub)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- p.Run(ctx) }()
		for i := int64(990); i < 1000; i++ {
			hub.Publish(marketdata.ClosedTopic, marketdata.CandleUpdate{
				InstrumentID: aaa.ID, Sub: marketdata.StreamSub{Symbol: "AAA", TF: marketdata.TF1m},
				T: listT + i*minute, O: 1, H: 1, L: 1, C: 1, Closed: true,
			})
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		cov, err := store.Coverage(t.Context(), marketdata.Series{InstrumentID: aaa.ID, TF: marketdata.TF1m}, all)
		if err != nil {
			t.Fatal(err)
		}
		if want := []marketdata.Range{{From: listT + 971*minute, To: listT + 981*minute}}; !cmp.Equal(want, cov) {
			t.Errorf("coverage after storing live bars = %+v, want only the loaded %+v", cov, want)
		}

		got, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, all, 30))
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(span(970, 999), times(got)); diff != "" {
			t.Errorf("bars (-want +got):\n%s", diff)
		}
		if want := (marketdata.Range{From: listT + 981*minute, To: listT + 1000*minute}); !slices.Contains(src.requests, want) {
			t.Errorf("requests = %+v, want one for the hole and the live bars, %+v", src.requests, want)
		}
	})
}

func TestHistoryAsksForNothingOlderThanTheSourcesDepth(t *testing.T) {
	for _, tt := range []struct {
		tf   marketdata.Timeframe
		want marketdata.Range
	}{
		// The source keeps 10 bars, the forming 1000 and 991 to 999.
		{marketdata.TF1m, marketdata.Range{From: listT + 991*minute, To: listT + 1000*minute}},
		// The 3m bar opening at 990 lacks a minute, so the oldest whole one opens at 993.
		{marketdata.TF3m, marketdata.Range{From: listT + 993*minute, To: listT + 999*minute}},
	} {
		store, src := newMemStore(), &source{}
		c := src.connector()
		c.depth, c.native = 10, []marketdata.Timeframe{marketdata.TF1m}
		h := marketdata.NewHistory(store, store, clock.NewFake(now), map[string]marketdata.Connector{"src": marketdata.Derive(c, clock.NewFake(now))})
		p, err := h.Candles(t.Context(), aaa, tt.tf, all, 100)
		if err != nil || !p.Complete {
			t.Fatalf("%v Candles = complete %v, %v; want complete at the depth", tt.tf, p.Complete, err)
		}
		if diff := cmp.Diff([]marketdata.Range{tt.want}, src.requests); diff != "" {
			t.Errorf("%v requests (-want +got):\n%s", tt.tf, diff)
		}
		if cov, _ := store.Coverage(t.Context(), marketdata.Series{InstrumentID: aaa.ID, TF: tt.tf}, all); len(cov) != 1 || cov[0].From != tt.want.From {
			t.Errorf("%v coverage = %+v, want none before %d", tt.tf, cov, tt.want.From)
		}
	}
}

func TestHistoryLoadsUpToTheLastClosedBarTheBarsMissedWhileTheServerWasStopped(t *testing.T) {
	store, src := newMemStore(), &source{}
	h := newHistory(store, src)
	// The stream stored bars up to 979 before the server stopped.
	var live []marketdata.Candle
	for i := int64(960); i < 980; i++ {
		live = append(live, marketdata.Candle{InstrumentID: aaa.ID, TF: marketdata.TF1m, T: listT + i*minute, O: 1, H: 1, L: 1, C: 1})
	}
	if err := store.UpsertCandles(t.Context(), live); err != nil {
		t.Fatal(err)
	}

	last, err := h.LastClosedT(t.Context(), aaa, marketdata.TF1m)
	if want := listT + 999*minute; err != nil || last != want {
		t.Fatalf("LastClosedT = %d, %v; want bar 999's %d, before the forming 1000", last, err, want)
	}
	got, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, marketdata.Range{From: 0, To: last + 1}, 40))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(span(960, 999), times(got)); diff != "" {
		t.Errorf("bars (-want +got):\n%s", diff)
	}

	// Without a connector the store is all there is.
	off := marketdata.NewHistory(store, store, clock.NewFake(now), nil)
	if last, err := off.LastClosedT(t.Context(), aaa, marketdata.TF1m); err != nil || last != listT+999*minute {
		t.Errorf("LastClosedT without a connector = %d, %v; want the newest stored bar", last, err)
	}
}

func TestHistoryFillsAGapInsideStoredHistoryWhenAPageIsRead(t *testing.T) {
	store, src := newMemStore(), &source{}
	h := newHistory(store, src)
	// An old load covers 900 to 949, and an old stream stored 970 to 979;
	// the server was stopped between them.
	if _, err := h.Candles(t.Context(), aaa, marketdata.TF1m, marketdata.Range{From: 0, To: listT + 950*minute}, 50); err != nil {
		t.Fatal(err)
	}
	var live []marketdata.Candle
	for i := int64(970); i < 980; i++ {
		live = append(live, marketdata.Candle{InstrumentID: aaa.ID, TF: marketdata.TF1m, T: listT + i*minute, O: 1, H: 1, L: 1, C: 1})
	}
	if err := store.UpsertCandles(t.Context(), live); err != nil {
		t.Fatal(err)
	}

	got, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, marketdata.Range{From: 0, To: listT + 980*minute}, 80))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(span(900, 979), times(got)); diff != "" {
		t.Errorf("bars (-want +got):\n%s", diff)
	}
	if want := (marketdata.Range{From: listT + 950*minute, To: listT + 980*minute}); src.requests[len(src.requests)-1] != want {
		t.Errorf("requests = %+v, want the last for the gap and the uncovered live bars, %+v", src.requests, want)
	}
}

func unrecoverable(t *testing.T, store *memStore) []marketdata.Range {
	t.Helper()
	gaps, err := store.UnrecoverableGaps(t.Context(), marketdata.Series{InstrumentID: aaa.ID, TF: marketdata.TF1m}, all)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]marketdata.Range, 0, len(gaps))
	for _, g := range gaps {
		if g.Reason != marketdata.GapSourceMissing {
			t.Errorf("gap %+v, want reason source_missing", g)
		}
		out = append(out, marketdata.Range{From: (g.From - listT) / minute, To: (g.To - listT) / minute})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func TestHistoryMarksAnOutageOfASourceWithABarForEveryPeriod(t *testing.T) {
	for _, tt := range []struct {
		name string
		caps []marketdata.Capability
		want []marketdata.Range
	}{
		{"every period", []marketdata.Capability{marketdata.CapabilityEveryPeriod}, []marketdata.Range{{From: 993, To: 996}}},
		// Minutes without trades, not missing ones.
		{"sparse", nil, nil},
	} {
		store, src := newMemStore(), &source{quiet: []int64{993, 994, 995}}
		c := src.connector()
		c.caps = tt.caps
		h := marketdata.NewHistory(store, store, clock.NewFake(now), map[string]marketdata.Connector{"src": c})
		got, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, all, 7))
		if err != nil || len(got) != 7 {
			t.Fatalf("%s: Candles = %d bars, %v", tt.name, len(got), err)
		}
		if diff := cmp.Diff(tt.want, unrecoverable(t, store)); diff != "" {
			t.Errorf("%s: unrecoverable gaps (-want +got):\n%s", tt.name, diff)
		}
	}
}

func TestHistoryTrimsAnUnrecoverableGapWhenABarIsLaterStoredInIt(t *testing.T) {
	store, src := newMemStore(), &source{quiet: []int64{993, 994, 995}}
	c := src.connector()
	c.caps = []marketdata.Capability{marketdata.CapabilityEveryPeriod}
	h := marketdata.NewHistory(store, store, clock.NewFake(now), map[string]marketdata.Connector{"src": c})
	if _, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 7); err != nil {
		t.Fatal(err)
	}
	// The source served 994 late, after it was marked missing.
	late := marketdata.Candle{InstrumentID: aaa.ID, TF: marketdata.TF1m, T: listT + 994*minute, O: 1, H: 1, L: 1, C: 1}
	if err := store.UpsertCandles(t.Context(), []marketdata.Candle{late}); err != nil {
		t.Fatal(err)
	}
	p, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 7)
	if err != nil {
		t.Fatal(err)
	}
	want := []marketdata.Range{{From: 993, To: 994}, {From: 995, To: 996}}
	if diff := cmp.Diff(want, unrecoverable(t, store)); diff != "" {
		t.Errorf("unrecoverable gaps (-want +got):\n%s", diff)
	}
	if len(p.Gaps) != 2 {
		t.Errorf("page gaps = %+v, want the two trimmed ones", p.Gaps)
	}
}

func TestHistoryMarksStoredBarsOlderThanTheSourcesDepthCutOffFromTheRest(t *testing.T) {
	store, src := newMemStore(), &source{}
	c := src.connector()
	c.depth = 10 // the forming 1000 and 991 to 999
	h := marketdata.NewHistory(store, store, clock.NewFake(now), map[string]marketdata.Connector{"src": c})
	// A stream stored 900 to 949, before the source's depth; 950 to 990 are
	// gone from the source. 960 to 969 were covered, as minutes without trades.
	var old []marketdata.Candle
	for i := int64(900); i < 950; i++ {
		old = append(old, marketdata.Candle{InstrumentID: aaa.ID, TF: marketdata.TF1m, T: listT + i*minute, O: 1, H: 1, L: 1, C: 1})
	}
	if err := store.UpsertCandles(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	if err := store.AddCoverage(t.Context(), marketdata.Series{InstrumentID: aaa.ID, TF: marketdata.TF1m}, marketdata.Range{From: listT + 960*minute, To: listT + 970*minute}); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		got, err := bars(h.Candles(t.Context(), aaa, marketdata.TF1m, all, 100))
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(append(span(900, 949), span(991, 999)...), times(got)); diff != "" {
			t.Errorf("bars (-want +got):\n%s", diff)
		}
	}
	// Once, though both loads found it.
	if diff := cmp.Diff([]marketdata.Range{{From: 950, To: 960}, {From: 970, To: 991}}, unrecoverable(t, store)); diff != "" {
		t.Errorf("unrecoverable gaps (-want +got):\n%s", diff)
	}
}

func TestHistoryDayOpenReadsTheStoreWhereItCoversTheDaysFirstMinute(t *testing.T) {
	store, src := newMemStore(), &source{}
	h := newHistory(store, src)
	day := listT
	if err := store.UpsertCandles(t.Context(), []marketdata.Candle{{InstrumentID: aaa.ID, TF: marketdata.TF1m, T: day, O: 42, H: 42, L: 42, C: 42}}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddCoverage(t.Context(), marketdata.Series{InstrumentID: aaa.ID, TF: marketdata.TF1m}, marketdata.Range{From: day, To: day + minute}); err != nil {
		t.Fatal(err)
	}
	open, ok, err := h.DayOpen(t.Context(), aaa, day)
	if err != nil || !ok || open != 42 {
		t.Errorf("DayOpen = %v, %v, %v, want 42 from the store", open, ok, err)
	}
	if len(src.requests) != 0 {
		t.Errorf("asked the source for %v, want nothing", src.requests)
	}
}

func TestHistoryDayOpenAsksTheSourceOnceAndLooksPastQuietMinutes(t *testing.T) {
	store, src := newMemStore(), &source{quiet: []int64{0, 1, 2}}
	h := newHistory(store, src)
	for range 2 {
		open, ok, err := h.DayOpen(t.Context(), aaa, listT)
		if err != nil || !ok || open != 1 {
			t.Fatalf("DayOpen = %v, %v, %v, want the open of minute 3", open, ok, err)
		}
	}
	got, err := store.Candles(t.Context(), marketdata.CandleRange{InstrumentID: aaa.ID, TF: marketdata.TF1m, From: listT, To: listT + 60*minute, Limit: 100})
	if err != nil || len(got) == 0 || got[0].T != listT+3*minute {
		t.Errorf("stored from %v, %v, want minute 3 first", got, err)
	}
	if diff := cmp.Diff([]marketdata.Range{{From: listT, To: listT + minute}, {From: listT + minute, To: listT + 60*minute}}, src.requests); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

func TestHistoryDayOpenReadsTheDaysFirstHourPastTheSourcesMinuteDepth(t *testing.T) {
	store, src := newMemStore(), &source{quiet: []int64{0, 1, 2}}
	c := src.connector()
	// 100 bars reach back past listT in 1h, but only to minute 901 in 1m.
	c.depth, c.native = 100, []marketdata.Timeframe{marketdata.TF1m, marketdata.TF1h}
	h := marketdata.NewHistory(store, store, clock.NewFake(now), map[string]marketdata.Connector{"src": c})
	open, ok, err := h.DayOpen(t.Context(), aaa, listT)
	if err != nil || !ok || open != 1 {
		t.Fatalf("DayOpen = %v, %v, %v, want the open of the first hour", open, ok, err)
	}
	if diff := cmp.Diff([]marketdata.Timeframe{marketdata.TF1h}, src.tfs); diff != "" {
		t.Errorf("timeframes asked for (-want +got):\n%s", diff)
	}
}

func TestHistoryLastPrefersTheFinestStoredBarThatClosedSince(t *testing.T) {
	store, src := newMemStore(), &source{}
	h := newHistory(store, src)
	bar := func(tf marketdata.Timeframe, m int64, c float64) marketdata.Candle {
		return marketdata.Candle{InstrumentID: aaa.ID, TF: tf, T: listT + m*minute, O: c, H: c, L: c, C: c}
	}
	// The 1m bar closed before since; the 1h one is newer but coarser than the 5m one.
	if err := store.UpsertCandles(t.Context(), []marketdata.Candle{
		bar(marketdata.TF1m, 900, 1), bar(marketdata.TF5m, 950, 5), bar(marketdata.TF1h, 960, 60),
	}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := h.Last(t.Context(), aaa, listT+902*minute)
	if err != nil || !ok || got.C != 5 {
		t.Errorf("Last = %v, %v, %v; want the 5m bar", got, ok, err)
	}
	if len(src.requests) != 0 {
		t.Errorf("asked the source for %v, want nothing", src.requests)
	}
}

func TestHistoryLastAsksTheSourceForItsLastMinuteWhenTheStoreHasNothingSince(t *testing.T) {
	store, src := newMemStore(), &source{}
	h := newHistory(store, src)
	got, ok, err := h.Last(t.Context(), aaa, listT+500*minute)
	if err != nil || !ok || got.TF != marketdata.TF1m || got.T != listT+999*minute {
		t.Fatalf("Last = %v, %v, %v; want the 1m bar of minute 999", got, ok, err)
	}
	if diff := cmp.Diff([]marketdata.Range{{From: listT + 999*minute, To: listT + 1000*minute}}, src.requests); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

func TestHistoryDayOpenIsUnknownBeforeTheDaysFirstBarCloses(t *testing.T) {
	store, src := newMemStore(), &source{}
	h := newHistory(store, src)
	// The day opening at the forming bar has no closed bar yet.
	day := listT + 1000*minute
	if _, ok, err := h.DayOpen(t.Context(), aaa, day); ok || err != nil {
		t.Errorf("DayOpen = %v, %v, want unknown", ok, err)
	}
}
