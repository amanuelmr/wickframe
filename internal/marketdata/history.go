// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata/session"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// SourceError is a failure of the source while loading history.
type SourceError struct {
	Source string
	Err    error
}

func (e *SourceError) Error() string { return "source " + e.Source + ": " + e.Err.Error() }
func (e *SourceError) Unwrap() error { return e.Err }

// History loads candles cache-first: from the store where its coverage
// reaches, and from the instrument's source for the rest, storing what it
// fetches.
type History struct {
	candles    CandleRepository
	store      HistoryStore
	clk        clock.Clock
	connectors Connectors
	adjuster   *Adjuster

	mu      sync.Mutex
	flights map[Series]*flight
}

type flight struct {
	done chan struct{}
	err  error
}

// HistoryStore keeps the coverage and gaps of each series.
type HistoryStore interface {
	CoverageRepository
	GapRepository
}

// HistoryOption configures a History.
type HistoryOption func(*History)

// WithAdjuster has Adjusted adjust bars for corporate actions with a; without
// it, Adjusted reads every adjustment raw.
func WithAdjuster(a *Adjuster) HistoryOption { return func(h *History) { h.adjuster = a } }

// NewHistory returns a History that fetches from connectors by source slug.
func NewHistory(candles CandleRepository, store HistoryStore, clk clock.Clock, connectors Connectors, opts ...HistoryOption) *History {
	if connectors == nil {
		connectors = ConnectorMap{}
	}
	h := &History{candles: candles, store: store, clk: clk, connectors: connectors, flights: make(map[Series]*flight)}
	for _, o := range opts {
		o(h)
	}
	return h
}

// maxRequests caps the windows and probes one Candles call asks the source
// for, so a sparse series pages back over several calls, not one long one.
const maxRequests = 3

// Page is the newest bars of a range, oldest first.
type Page struct {
	Candles []Candle
	// Complete tells whether the range holds no bars older than Candles,
	// because the source keeps none or has none. Otherwise Before is the end
	// of the older part not yet searched.
	Complete bool
	Before   int64
	// Gaps are the unrecoverable gaps from the first of Candles on, oldest
	// first.
	Gaps []Range
	// Adjusted and Until are those of Adjusted.Token and Adjusted.Until for a
	// page read adjusted.
	Adjusted string
	Until    int64
}

// Adjusted returns Candles adjusted as adj for corporate actions
// (04-market-data §9).
func (h *History) Adjusted(ctx context.Context, in Instrument, tf Timeframe, adj Adjustment, r Range, limit int) (Page, error) {
	p, err := h.Candles(ctx, in, tf, r, limit)
	if err != nil {
		return p, err
	}
	a, err := h.Adjust(ctx, in, tf, adj, p.Candles)
	p.Candles, p.Adjusted, p.Until = a.Candles, a.Token, a.Until
	return p, err
}

// Adjust adjusts bars read otherwise, as Adjusted does.
func (h *History) Adjust(ctx context.Context, in Instrument, tf Timeframe, adj Adjustment, bars []Candle) (Adjusted, error) {
	if h.adjuster == nil {
		return Adjusted{Candles: bars, Until: math.MaxInt64}, nil
	}
	return h.adjuster.Adjust(ctx, in, tf, adj, bars)
}

// ActionsVersion is the Adjuster's Version, 0 without one.
func (h *History) ActionsVersion() int64 {
	if h.adjuster == nil {
		return 0
	}
	return h.adjuster.Version()
}

// Candles returns the newest limit candles of an instrument with
// r.From <= T < r.To, oldest first. It first fetches from the source the parts
// of the span those candles can occupy that the store does not cover, from
// the oldest bar the source keeps up to the last closed bar. When the source
// has no bars for periods without trades, it searches further back, asking
// for at most maxRequests windows and probes. A source failure is a
// *SourceError.
func (h *History) Candles(ctx context.Context, in Instrument, tf Timeframe, r Range, limit int) (Page, error) {
	s := Series{InstrumentID: in.ID, TF: tf}
	c := h.connectors.Connector(in.Source)
	if c == nil {
		return h.page(ctx, in, tf, r, r.From, limit)
	}
	now := h.clk.Now()
	// Bars opening before the forming bar have closed.
	end := min(r.To, formingOpen(now, tf, in.Session).UnixMilli())
	floor := r.From
	// Older bars are gone from the source, not missing from the market.
	if oldest, ok := oldestOpen(c.Info(), tf, now, in.Session); ok {
		floor = max(floor, min(oldest, end))
		if r.From < oldest {
			if err := h.markBeyondDepth(ctx, s, oldest); err != nil {
				return Page{}, err
			}
		}
	}
	day := int64(-1) // the open of the day the last probe found bars in
	for asked := 0; end > floor; asked++ {
		if asked == maxRequests {
			return h.page(ctx, in, tf, r, end, limit)
		}
		last := barOpen(time.UnixMilli(end-1), tf, in.Session)
		window := Range{From: barsBefore(last, tf, limit-1).UnixMilli(), To: end}
		if day >= 0 {
			window.From = min(window.From, day)
		}
		window.From = max(window.From, floor)
		if err := h.once(ctx, s, func(ctx context.Context) error {
			return h.fill(ctx, c, in, tf, window)
		}); err != nil {
			return Page{}, err
		}
		end = window.From
		p, err := h.page(ctx, in, tf, r, end, limit)
		if err != nil || len(p.Candles) >= limit {
			return p, err
		}
		if end == floor || slices.ContainsFunc(p.Candles, func(c Candle) bool { return c.T < window.To }) {
			continue
		}
		// An empty window may be a quiet stretch or the time before the
		// listing: the newest daily bar before it tells which.
		if asked++; asked == maxRequests {
			return p, nil
		}
		var found bool
		if day, found, err = newestDay(ctx, c, in, end); err != nil {
			return Page{}, err
		}
		if !found {
			break
		}
		end = max(floor, min(end, day+dayLength))
	}
	return h.page(ctx, in, tf, r, r.From, limit)
}

// Last returns an instrument's newest closed bar that closed at or after
// since: the newest stored one in the finest intraday timeframe that has one,
// otherwise its newest closed 1m bar as Candles finds it, one source request
// when the last minute traded. It reports false when there is none.
func (h *History) Last(ctx context.Context, in Instrument, since int64) (Candle, bool, error) {
	now := h.clk.Now().UnixMilli()
	for tf := TF1m; tf <= TF12h; tf++ {
		length, _ := BarLength(tf)
		// A bar opening a length before since closes at or after it.
		cs, err := h.candles.Candles(ctx, CandleRange{InstrumentID: in.ID, TF: tf, From: since - length.Milliseconds(), To: now, Limit: 1})
		if err != nil {
			return Candle{}, false, fmt.Errorf("history %s: %w", in.Key(), err)
		}
		if len(cs) > 0 {
			return cs[0], true, nil
		}
	}
	p, err := h.Candles(ctx, in, TF1m, Range{From: since - 60_000, To: now}, 1)
	if err != nil || len(p.Candles) == 0 {
		return Candle{}, false, err
	}
	return p.Candles[0], true, nil
}

// DayOpen returns the open of an instrument's first 1m bar at or after day, a
// UTC midnight: the price its day opened at. It reads the store where its
// coverage reaches and the source otherwise, as Candles does, and reports false
// while the day has no closed bar.
func (h *History) DayOpen(ctx context.Context, in Instrument, day int64) (float64, bool, error) {
	tf, per, windows := TF1m, int64(1), []int64{1, 60, 1440}
	// Past the source's 1m depth, such as Kraken's 12 hours, the day's first
	// 1h bar opens with the same trade.
	if c := h.connectors.Connector(in.Source); c != nil {
		if oldest, ok := oldestOpen(c.Info(), TF1m, h.clk.Now(), in.Session); ok && oldest > day {
			tf, per, windows = TF1h, 60, []int64{60, 1440}
		}
	}
	// A series that trades every minute has the bar in the first minute; a
	// sparse one is looked for further on.
	for _, minutes := range windows {
		p, err := h.Candles(ctx, in, tf, Range{From: day, To: day + minutes*60_000}, int(minutes/per))
		if err != nil {
			return 0, false, err
		}
		if len(p.Candles) > 0 {
			return p.Candles[0].O, true, nil
		}
	}
	return 0, false, nil
}

// LastClosedT returns the open time of an instrument's newest closed bar: for
// a source history loads from, the bar before the forming one, which a load
// fetches if the store lacks it, as after the server was stopped; otherwise
// the newest stored bar.
func (h *History) LastClosedT(ctx context.Context, in Instrument, tf Timeframe) (int64, error) {
	stored, err := h.candles.LastCandleT(ctx, in.ID, tf)
	if err != nil {
		return 0, fmt.Errorf("history %s: %w", in.Key(), err)
	}
	if h.connectors.Connector(in.Source) == nil {
		return stored, nil
	}
	return max(stored, barsBefore(formingOpen(h.clk.Now(), tf, in.Session), tf, 1).UnixMilli()), nil
}

// page reads the newest limit bars of r from the store that open at or after
// from, which is r.From when the range holds no older bars.
func (h *History) page(ctx context.Context, in Instrument, tf Timeframe, r Range, from int64, limit int) (Page, error) {
	cs, err := h.candles.Candles(ctx, CandleRange{InstrumentID: in.ID, TF: tf, From: from, To: r.To, Limit: limit})
	if err != nil {
		return Page{}, fmt.Errorf("history %s: %w", in.Key(), err)
	}
	if err := h.dropFilled(ctx, Series{InstrumentID: in.ID, TF: tf}, cs); err != nil {
		return Page{}, err
	}
	// A page holds every bar the source has in its span, so a period missing
	// from a source with a bar for every period is one the source lacks.
	if c := h.connectors.Connector(in.Source); c != nil && slices.Contains(c.Info().Capabilities, CapabilityEveryPeriod) {
		if err := h.markMissing(ctx, Series{InstrumentID: in.ID, TF: tf}, holes(cs, tf)); err != nil {
			return Page{}, err
		}
	}
	lo := from
	if len(cs) > 0 {
		lo = cs[0].T
	}
	gaps, err := h.store.UnrecoverableGaps(ctx, Series{InstrumentID: in.ID, TF: tf}, Range{From: lo, To: r.To})
	if err != nil {
		return Page{}, fmt.Errorf("history %s: %w", in.Key(), err)
	}
	p := Page{Candles: cs, Complete: from <= r.From, Before: from}
	for _, g := range gaps {
		p.Gaps = append(p.Gaps, g.Range)
	}
	return p, nil
}

const dayLength = 24 * 60 * 60 * 1000

// newestDay returns the open of the newest daily bar the source has opening
// before t, among as many as one request returns, if it has one.
func newestDay(ctx context.Context, c Connector, in Instrument, t int64) (int64, bool, error) {
	n := int64(c.Info().Limits.MaxBarsPerRequest)
	if n == 0 {
		n = 1000
	}
	cs, err := c.History(ctx, HistoryRequest{Symbol: in.Symbol, TF: TF1D, From: max(0, t-n*dayLength), To: t})
	if err != nil {
		return 0, false, &SourceError{Source: in.Source, Err: err}
	}
	if len(cs) == 0 {
		return 0, false, nil
	}
	return cs[len(cs)-1].T, true, nil
}

// once runs fill after any fill of the same series already in flight, so
// concurrent loads of a series ask the source once: the later ones find the
// range covered. A fill is detached from ctx, so one caller leaving does not
// fail the others.
func (h *History) once(ctx context.Context, s Series, fill func(context.Context) error) error {
	for {
		h.mu.Lock()
		f := h.flights[s]
		mine := f == nil
		if mine {
			f = &flight{done: make(chan struct{})}
			h.flights[s] = f
			go func() {
				f.err = fill(context.WithoutCancel(ctx))
				h.mu.Lock()
				delete(h.flights, s)
				h.mu.Unlock()
				close(f.done)
			}()
		}
		h.mu.Unlock()
		select {
		case <-f.done:
		case <-ctx.Done():
			return fmt.Errorf("history: %w", ctx.Err())
		}
		if mine {
			return f.err
		}
	}
}

// fill fetches the parts of window that coverage lacks, stores them and
// records them as covered, including periods in which the source had no bars.
func (h *History) fill(ctx context.Context, c Connector, in Instrument, tf Timeframe, window Range) error {
	s := Series{InstrumentID: in.ID, TF: tf}
	covered, err := h.store.Coverage(ctx, s, window)
	if err != nil {
		return fmt.Errorf("history %s: %w", in.Key(), err)
	}
	for _, gap := range missing(window, covered) {
		cs, err := c.History(ctx, HistoryRequest{Symbol: in.Symbol, TF: tf, From: gap.From, To: gap.To})
		if err != nil {
			return &SourceError{Source: in.Source, Err: err}
		}
		for i := range cs {
			cs[i].InstrumentID = in.ID
		}
		if err := h.candles.UpsertCandles(ctx, cs); err != nil {
			return fmt.Errorf("history %s: %w", in.Key(), err)
		}
		if err := h.store.AddCoverage(ctx, s, gap); err != nil {
			return fmt.Errorf("history %s: %w", in.Key(), err)
		}
	}
	return nil
}

// markBeyondDepth records as unrecoverable the stretch between the newest
// stored bar older than the oldest bar the source keeps and that bar, where no
// load covered it: the source no longer has those bars.
func (h *History) markBeyondDepth(ctx context.Context, s Series, oldest int64) error {
	below, err := h.candles.Candles(ctx, CandleRange{InstrumentID: s.InstrumentID, TF: s.TF, To: oldest, Limit: 1})
	if err != nil || len(below) == 0 {
		return err //nolint:wrapcheck // the store's error names the series
	}
	r := Range{From: barsBefore(time.UnixMilli(below[0].T).UTC(), s.TF, -1).UnixMilli(), To: oldest}
	if r.From >= r.To {
		return nil
	}
	covered, err := h.store.Coverage(ctx, s, r)
	if err != nil {
		return fmt.Errorf("history %d/%d: %w", s.InstrumentID, s.TF, err)
	}
	return h.markMissing(ctx, s, missing(r, covered))
}

// markMissing records each range the source has no bars for as an
// unrecoverable gap, unless one is recorded there already.
func (h *History) markMissing(ctx context.Context, s Series, ranges []Range) error {
	for _, r := range ranges {
		known, err := h.store.UnrecoverableGaps(ctx, s, r)
		if err != nil {
			return fmt.Errorf("history %d/%d: %w", s.InstrumentID, s.TF, err)
		}
		if len(known) > 0 {
			continue
		}
		now := h.clk.Now()
		gap := Gap{ID: id.New(now), Series: s, Range: r, Reason: GapSourceMissing, Status: GapUnrecoverable, UpdatedAt: now.UnixMilli()}
		if err := h.store.AddGap(ctx, gap); err != nil {
			return fmt.Errorf("history %d/%d: %w", s.InstrumentID, s.TF, err)
		}
	}
	return nil
}

// dropFilled drops the unrecoverable gaps that hold one of cs, as when a
// source served a just-closed bar late. A source with a bar for every period
// then has its remaining holes marked again.
func (h *History) dropFilled(ctx context.Context, s Series, cs []Candle) error {
	if len(cs) == 0 {
		return nil
	}
	gaps, err := h.store.UnrecoverableGaps(ctx, s, Range{From: cs[0].T, To: cs[len(cs)-1].T + 1})
	if err != nil {
		return fmt.Errorf("history %d/%d: %w", s.InstrumentID, s.TF, err)
	}
	for _, g := range gaps {
		i, _ := slices.BinarySearchFunc(cs, g.From, func(c Candle, t int64) int { return cmp.Compare(c.T, t) })
		if i == len(cs) || cs[i].T >= g.To {
			continue
		}
		if err := h.store.SetGapStatus(ctx, g.ID, GapBackfilled, h.clk.Now().UnixMilli()); err != nil {
			return fmt.Errorf("history %d/%d: %w", s.InstrumentID, s.TF, err)
		}
	}
	return nil
}

// holes returns the periods between bars, oldest first, that have none.
func holes(cs []Candle, tf Timeframe) []Range {
	var out []Range
	for i := 1; i < len(cs); i++ {
		if next := barsBefore(time.UnixMilli(cs[i-1].T).UTC(), tf, -1).UnixMilli(); next < cs[i].T {
			out = append(out, Range{From: next, To: cs[i].T})
		}
	}
	return out
}

// missing returns the parts of r outside covered, which is sorted and does
// not overlap.
func missing(r Range, covered []Range) []Range {
	var gaps []Range
	from := r.From
	for _, c := range covered {
		if c.From > from {
			gaps = append(gaps, Range{From: from, To: min(c.From, r.To)})
		}
		from = max(from, c.To)
	}
	if from < r.To {
		gaps = append(gaps, Range{From: from, To: r.To})
	}
	return gaps
}

// barOpen returns the open time of the bar of tf containing t in a market with
// the named session. Bars of an hour or longer in a session market are counted
// from each day's regular open (9:30 in New York), so the first of a regular
// session opens with it; other intraday bars are aligned to the Unix epoch.
// Days start at midnight UTC, weeks on Monday and months on the 1st, which for
// a session market labels each bar by its trading date (package session).
func barOpen(t time.Time, tf Timeframe, sessionName string) time.Time {
	if d, ok := BarLength(tf); ok {
		if c, ok := session.Lookup(sessionName); ok && d >= time.Hour {
			a := c.Anchor(t)
			n := t.Sub(a) / d
			if t.Before(a.Add(n * d)) {
				n--
			}
			return a.Add(n * d).UTC()
		}
		ms := t.UnixMilli()
		return time.UnixMilli(ms - ms%d.Milliseconds()).UTC()
	}
	y, m, d := t.UTC().Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	if tf == TF1W {
		return day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
	}
	if tf == TF1M {
		return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	}
	return day
}

// barsBefore returns the open time n bars of tf before the bar opening at open.
func barsBefore(open time.Time, tf Timeframe, n int) time.Time {
	if d, ok := BarLength(tf); ok {
		return open.Add(-time.Duration(n) * d)
	}
	if tf == TF1W {
		return open.AddDate(0, 0, -7*n)
	}
	if tf == TF1M {
		return open.AddDate(0, -n, 0)
	}
	return open.AddDate(0, 0, -n)
}
