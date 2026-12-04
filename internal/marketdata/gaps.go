// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/platform/retry"
)

var gapBackoff = retry.Backoff{Base: time.Second, Max: time.Minute}

// Gaps records the closed bars a streamed series missed while its stream was
// down.
type Gaps struct {
	gaps    GapRepository
	candles CandleRepository
	clk     clock.Clock
	log     *slog.Logger

	mu      sync.Mutex
	resumed []resumption
	wake    chan struct{}
}

// resumption is a series' first closed bar since its stream started.
type resumption struct {
	s Series
	t int64
}

// NewGaps returns Gaps that compares resumed series with the store.
func NewGaps(gaps GapRepository, candles CandleRepository, clk clock.Clock, log *slog.Logger) *Gaps {
	return &Gaps{gaps: gaps, candles: candles, clk: clk, log: log, wake: make(chan struct{}, 1)}
}

// Resumed reports a series' first closed bar since its stream started or
// restarted, opening at t. It never blocks.
func (g *Gaps) Resumed(s Series, t int64) {
	g.mu.Lock()
	g.resumed = append(g.resumed, resumption{s, t})
	g.mu.Unlock()
	select {
	case g.wake <- struct{}{}:
	default:
	}
}

// Run records gaps until ctx is done, retrying with backoff while the store
// fails.
func (g *Gaps) Run(ctx context.Context) error {
	for failures := 0; ; {
		wait := g.wake
		var retry <-chan time.Time
		if err := g.detect(ctx); err != nil && ctx.Err() == nil {
			delay := gapBackoff.Delay(failures)
			failures++
			g.log.Warn("gap tracking failed", logx.KeyErr, err, "retry_in", delay)
			wait, retry = nil, time.After(delay)
		} else {
			failures = 0
		}
		select {
		case <-ctx.Done():
			return nil
		case <-wait:
		case <-retry:
		}
	}
}

// detect records a disconnect gap for each resumed series whose bars stop
// short of its first bar since resuming. A series with no stored bars before
// it has no gap: its history loads cache-first.
func (g *Gaps) detect(ctx context.Context) error {
	for {
		g.mu.Lock()
		if len(g.resumed) == 0 {
			g.mu.Unlock()
			return nil
		}
		r := g.resumed[0]
		g.mu.Unlock()
		last, err := g.candles.Candles(ctx, CandleRange{InstrumentID: r.s.InstrumentID, TF: r.s.TF, To: r.t, Limit: 1})
		if err != nil {
			return fmt.Errorf("gap %d/%d: %w", r.s.InstrumentID, r.s.TF, err)
		}
		if len(last) > 0 {
			from := barsBefore(time.UnixMilli(last[0].T).UTC(), r.s.TF, -1).UnixMilli()
			if from < r.t {
				now := g.clk.Now()
				gap := Gap{
					ID: id.New(now), Series: r.s, Range: Range{From: from, To: r.t},
					Reason: GapDisconnect, Status: GapPending, UpdatedAt: now.UnixMilli(),
				}
				if err := g.gaps.AddGap(ctx, gap); err != nil {
					return fmt.Errorf("gap %d/%d: %w", r.s.InstrumentID, r.s.TF, err)
				}
			}
		}
		g.mu.Lock()
		g.resumed = g.resumed[1:]
		g.mu.Unlock()
	}
}
