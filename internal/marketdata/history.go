// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"fmt"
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
	flights map[flightKey]*flight
}

type flightKey struct {
	s Series
	r Range
}

type flight struct {
	done chan struct{}
	err  error
}

// NewHistory returns a History that fetches from connectors by source slug.
func NewHistory(candles CandleRepository, coverage CoverageRepository, clk clock.Clock, connectors map[string]Connector) *History {
	return &History{candles: candles, coverage: coverage, clk: clk, connectors: connectors, flights: make(map[flightKey]*flight)}
}

// Candles returns the newest limit candles of an instrument with
// r.From <= T < r.To, oldest first. It first fetches from the source the parts
// of the span those candles can occupy that the store does not cover, up to
// the last closed bar. A source failure is a *SourceError.
func (h *History) Candles(ctx context.Context, in Instrument, tf Timeframe, r Range, limit int) ([]Candle, error) {
	s := Series{InstrumentID: in.ID, TF: tf}
	if c := h.connectors[in.Source]; c != nil {
		length := maxBarLength(tf).Milliseconds()
		// A bar opening before this has closed.
		end := min(r.To, h.clk.Now().UnixMilli()-length+1)
		window := Range{From: max(r.From, end-int64(limit)*length), To: end}
		if window.From < window.To {
			if err := h.once(ctx, flightKey{s, window}, func(ctx context.Context) error {
				return h.fill(ctx, c, in, tf, window)
			}); err != nil {
				return nil, err
			}
		}
	}
	cs, err := h.candles.Candles(ctx, CandleRange{InstrumentID: in.ID, TF: tf, From: r.From, To: r.To, Limit: limit})
	if err != nil {
		return nil, fmt.Errorf("history %s: %w", in.Key(), err)
	}
	return cs, nil
}

// once runs fill for a key, or waits for the run already in flight. The run
// is detached from ctx, so one caller leaving does not fail the others.
func (h *History) once(ctx context.Context, key flightKey, fill func(context.Context) error) error {
	h.mu.Lock()
	f := h.flights[key]
	if f == nil {
		f = &flight{done: make(chan struct{})}
		h.flights[key] = f
		go func() {
			f.err = fill(context.WithoutCancel(ctx))
			h.mu.Lock()
			delete(h.flights, key)
			h.mu.Unlock()
			close(f.done)
		}()
	}
	h.mu.Unlock()
	select {
	case <-f.done:
		return f.err
	case <-ctx.Done():
		return fmt.Errorf("history: %w", ctx.Err())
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

// maxBarLength is a timeframe's longest bar: its fixed length, or the longest
// day, week or month.
func maxBarLength(tf Timeframe) time.Duration {
	if d, ok := BarLength(tf); ok {
		return d
	}
	day := 25 * time.Hour // a day that gains an hour at a DST change
	if tf == TF1D {
		return day
	}
	if tf == TF1W {
		return 7 * day
	}
	return 31 * day
}
