// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/platform/retry"
)

var gapBackoff = retry.Backoff{Base: time.Second, Max: time.Minute}

// GapStore is the storage Gaps reads and writes.
type GapStore interface {
	GapRepository
	CandleRepository
	InstrumentRepository
}

// Gaps records the closed bars a streamed series missed while its stream was
// down, and backfills them from the source.
type Gaps struct {
	store   GapStore
	history *History
	hub     *bus.Hub[CandleUpdate]
	notices *bus.Hub[Gap]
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

// NewGaps returns Gaps that fetches through history, publishes recovered bars
// on hub's ClosedTopic, and publishes each gap it closes on notices under the
// series' CandleTopic.
func NewGaps(store GapStore, history *History, hub *bus.Hub[CandleUpdate], notices *bus.Hub[Gap], clk clock.Clock, log *slog.Logger) *Gaps {
	return &Gaps{store: store, history: history, hub: hub, notices: notices, clk: clk, log: log, wake: make(chan struct{}, 1)}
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

// Run records and backfills gaps until ctx is done, starting with those still
// pending, and retries with backoff while the store or a source fails.
func (g *Gaps) Run(ctx context.Context) error {
	for failures := 0; ; {
		wait := g.wake
		var retry <-chan time.Time
		err := g.detect(ctx)
		if err == nil {
			err = g.backfill(ctx)
		}
		if err != nil && ctx.Err() == nil {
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
		last, err := g.store.Candles(ctx, CandleRange{InstrumentID: r.s.InstrumentID, TF: r.s.TF, To: r.t, Limit: 1})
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
				if err := g.store.AddGap(ctx, gap); err != nil {
					return fmt.Errorf("gap %d/%d: %w", r.s.InstrumentID, r.s.TF, err)
				}
			}
		}
		g.mu.Lock()
		g.resumed = g.resumed[1:]
		g.mu.Unlock()
	}
}

// backfill recovers the pending gaps, oldest first. Gaps of sources that are
// not enabled stay pending.
func (g *Gaps) backfill(ctx context.Context) error {
	pending, err := g.store.PendingGaps(ctx)
	if err != nil {
		return fmt.Errorf("backfill: %w", err)
	}
	if len(pending) == 0 {
		return nil
	}
	instruments := make(map[int32]Instrument)
	for source := range g.history.connectors {
		ins, err := g.store.SourceInstruments(ctx, source)
		if err != nil {
			return fmt.Errorf("backfill: %w", err)
		}
		for _, in := range ins {
			instruments[in.ID] = in
		}
	}
	for _, gap := range pending {
		if in, ok := instruments[gap.InstrumentID]; ok {
			if err := g.recover(ctx, in, gap); err != nil {
				return err
			}
		}
	}
	return nil
}

// recover fetches a gap's bars the store lacks, publishes all its bars as
// closed, oldest first, and closes the gap. The part older than the source's
// history depth cannot be fetched, which makes the gap unrecoverable.
func (g *Gaps) recover(ctx context.Context, in Instrument, gap Gap) error {
	c := g.history.connectors[in.Source]
	r, status := gap.Range, GapBackfilled
	if depth := c.Info().Limits.HistoryDepth; depth > 0 {
		// The forming bar is one of the depth bars.
		oldest := barsBefore(barOpen(g.clk.Now(), gap.TF), gap.TF, depth-1).UnixMilli()
		if r.From < oldest {
			r.From, status = min(oldest, r.To), GapUnrecoverable
		}
	}
	var cs []Candle
	if r.From < r.To {
		err := g.history.once(ctx, gap.Series, func(ctx context.Context) error {
			return g.history.fill(ctx, c, in, gap.TF, r)
		})
		if err != nil {
			return fmt.Errorf("backfill %s [%d, %d): %w", in.Key(), r.From, r.To, err)
		}
		cs, err = g.store.Candles(ctx, CandleRange{InstrumentID: in.ID, TF: gap.TF, From: r.From, To: r.To, Limit: math.MaxInt32})
		if err != nil {
			return fmt.Errorf("backfill %s: %w", in.Key(), err)
		}
		sub := StreamSub{Symbol: in.Symbol, TF: gap.TF}
		for _, b := range cs {
			g.hub.Publish(ClosedTopic, CandleUpdate{
				InstrumentID: in.ID, Sub: sub, T: b.T, O: b.O, H: b.H, L: b.L, C: b.C, V: b.V, Closed: true, Rev: b.Rev,
			})
		}
	}
	gap.Status, gap.UpdatedAt = status, g.clk.Now().UnixMilli()
	if err := g.store.SetGapStatus(ctx, gap.ID, gap.Status, gap.UpdatedAt); err != nil {
		return fmt.Errorf("backfill %s: %w", in.Key(), err)
	}
	g.notices.Publish(CandleTopic(in.ID, gap.TF), gap)
	g.log.Info("backfilled a gap", "instrument", in.Key(), "tf", gap.TF.String(), "from", r.From, "to", r.To, "status", gap.Status, "bars", len(cs))
	return nil
}
