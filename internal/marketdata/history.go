// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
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
	coverage   CoverageRepository
	clk        clock.Clock
	connectors map[string]Connector // by source slug

	mu      sync.Mutex
	flights map[Series]*flight
}

type flight struct {
	done chan struct{}
	err  error
}

// NewHistory returns a History that fetches from connectors by source slug.
func NewHistory(candles CandleRepository, coverage CoverageRepository, clk clock.Clock, connectors map[string]Connector) *History {
	return &History{candles: candles, coverage: coverage, clk: clk, connectors: connectors, flights: make(map[Series]*flight)}
}

// Candles returns the newest limit candles of an instrument with
// r.From <= T < r.To, oldest first. It first fetches from the source the parts
// of the span those candles can occupy that the store does not cover, from
// the oldest bar the source keeps up to the last closed bar. A source failure
// is a *SourceError.
func (h *History) Candles(ctx context.Context, in Instrument, tf Timeframe, r Range, limit int) ([]Candle, error) {
	s := Series{InstrumentID: in.ID, TF: tf}
	c := h.connectors[in.Source]
	// Bars opening before the forming bar have closed.
	end := min(r.To, barOpen(h.clk.Now(), tf).UnixMilli())
	for {
		window := Range{From: end, To: end}
		if c != nil && end > r.From {
			last := barOpen(time.UnixMilli(end-1), tf)
			window.From = max(r.From, barsBefore(last, tf, limit-1).UnixMilli())
			// Older bars are gone from the source, not missing from the market.
			if oldest, ok := oldestOpen(c.Info(), tf, h.clk.Now()); ok {
				window.From = max(window.From, min(oldest, end))
			}
		}
		if window.From < end {
			if err := h.once(ctx, s, func(ctx context.Context) error {
				return h.fill(ctx, c, in, tf, window)
			}); err != nil {
				return nil, err
			}
		}
		cs, err := h.candles.Candles(ctx, CandleRange{InstrumentID: in.ID, TF: tf, From: r.From, To: r.To, Limit: limit})
		if err != nil {
			return nil, fmt.Errorf("history %s: %w", in.Key(), err)
		}
		// A source without bars for periods without trades leaves a window
		// short; the one before it is fetched too, unless this one was empty,
		// as before the source's first bar.
		if len(cs) >= limit || window.From == end || !slices.ContainsFunc(cs, func(c Candle) bool { return c.T >= window.From && c.T < end }) {
			return cs, nil
		}
		end = window.From
	}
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
	covered, err := h.coverage.Coverage(ctx, s, window)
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
		if err := h.coverage.AddCoverage(ctx, s, gap); err != nil {
			return fmt.Errorf("history %s: %w", in.Key(), err)
		}
	}
	return nil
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

// barOpen returns the open time of the bar of tf containing t. Days start at
// midnight UTC, weeks on Monday and months on the 1st: the daily boundary of
// crypto markets, the only ones so far.
func barOpen(t time.Time, tf Timeframe) time.Time {
	if d, ok := BarLength(tf); ok {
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
