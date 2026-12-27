// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata/session"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

// Derive returns c serving every timeframe. A timeframe c lacks is built from
// the coarsest one it has whose bars nest in it (04-market-data §5.2), for
// history from NativeTimeframes and for streams from StreamTimeframes. A
// connector whose instruments all trade in one session names it with a
// Session method, and its bars are bucketed in that session (barOpen).
func Derive(c Connector, clk clock.Clock) Connector {
	d := &deriving{Connector: c, clk: clk}
	if s, ok := c.(interface{ Session() string }); ok {
		d.session = s.Session()
	}
	return d
}

type deriving struct {
	Connector
	clk     clock.Clock
	session string
}

// base returns the timeframe tf is built from: tf itself when have has it,
// else the coarsest timeframe in have whose bars nest in tf's.
func base(have []Timeframe, tf Timeframe) (Timeframe, bool) {
	if slices.Contains(have, tf) {
		return tf, true
	}
	for f := tf - 1; f >= TF1m; f-- {
		if slices.Contains(have, f) && nests(f, tf) {
			return f, true
		}
	}
	return 0, false
}

// nests reports whether every bar of tf is made of whole bars of the finer f.
func nests(f, tf Timeframe) bool {
	fl, intraday := BarLength(f)
	if tl, ok := BarLength(tf); ok {
		return f < tf && tl%fl == 0
	}
	return f < tf && (f == TF1D || intraday && (24*time.Hour)%fl == 0)
}

// nextOpen returns the open time of the bar after the one opening at open.
func nextOpen(open time.Time, tf Timeframe) time.Time { return barsBefore(open, tf, -1) }

// barClose returns when the bar of tf opening at open closes: at the next
// bar's open, or in a session market at the session's close if that is
// sooner, as for an hourly bar opening at 15:30 in New York.
func barClose(open time.Time, tf Timeframe, sessionName string) time.Time {
	end := nextOpen(open, tf)
	if _, intraday := BarLength(tf); intraday {
		if c, ok := session.Lookup(sessionName); ok {
			if h := c.NextSession(open); h.Close.Before(end) {
				end = h.Close
			}
		}
	}
	return end
}

// formingOpen returns the open time of the oldest bar of tf not closed at
// now: the one now falls in, or the next if a session's close ended it.
func formingOpen(now time.Time, tf Timeframe, sessionName string) time.Time {
	open := barOpen(now, tf, sessionName)
	if !barClose(open, tf, sessionName).After(now) {
		return nextOpen(open, tf)
	}
	return open
}

// oldestOpen returns the open time of the oldest bar of tf the source still
// serves at now, or false when it serves them all.
func oldestOpen(info ConnectorInfo, tf Timeframe, now time.Time, sessionName string) (int64, bool) {
	depth := info.Limits.HistoryDepth
	if depth == 0 {
		return 0, false
	}
	b, ok := base(info.NativeTimeframes, tf)
	if !ok {
		b = tf
	}
	// The forming bar is one of the depth bars.
	oldest := barsBefore(barOpen(now, b, sessionName), b, depth-1)
	open := barOpen(oldest, tf, sessionName)
	if open.Before(oldest) {
		open = nextOpen(open, tf)
	}
	return open.UnixMilli(), true
}

// History implements Connector.
func (d *deriving) History(ctx context.Context, req HistoryRequest) ([]Candle, error) {
	b, ok := base(d.Info().NativeTimeframes, req.TF)
	if !ok {
		return nil, fmt.Errorf("history %s %v: no timeframe to build it from: %w", req.Symbol, req.TF, ErrRefused)
	}
	if b == req.TF {
		return d.Connector.History(ctx, req) //nolint:wrapcheck // the connector's own error
	}
	now := d.clk.Now()
	if oldest, ok := oldestOpen(d.Info(), req.TF, now, d.session); ok {
		req.From = max(req.From, oldest) // older buckets lack their first bars
	}
	// The last bar may close after To, and the forming bar is left out.
	end := min(nextOpen(barOpen(time.UnixMilli(req.To-1), req.TF, d.session), req.TF).UnixMilli(), formingOpen(now, req.TF, d.session).UnixMilli())
	if req.From >= end {
		return nil, nil
	}
	parts, err := d.Connector.History(ctx, HistoryRequest{Symbol: req.Symbol, TF: b, From: req.From, To: end})
	if err != nil {
		return nil, err //nolint:wrapcheck // the connector's own error
	}
	var out []Candle
	for i := 0; i < len(parts); {
		open := barOpen(time.UnixMilli(parts[i].T), req.TF, d.session).UnixMilli()
		c := Candle{TF: req.TF, T: open, O: parts[i].O, H: parts[i].H, L: parts[i].L, Derived: true}
		for ; i < len(parts) && barOpen(time.UnixMilli(parts[i].T), req.TF, d.session).UnixMilli() == open; i++ {
			c.H, c.L, c.C, c.V = max(c.H, parts[i].H), min(c.L, parts[i].L), parts[i].C, c.V+parts[i].V
		}
		if open >= req.From && open < req.To {
			out = append(out, c)
		}
	}
	return out, nil
}

// Stream implements Connector. A derived series folds the bars of its base
// series. The bars of its first bucket that closed before the stream started
// are fetched with History, so its first bar is complete; that bar's volume
// is summed in another order than History's, so its last bits may differ.
func (d *deriving) Stream(ctx context.Context, subs []StreamSub, changes <-chan []StreamSub, sink StreamSink) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	f := &folder{d: d, ctx: ctx, cancel: cancel, sink: sink, have: d.Info().StreamTimeframes, folds: map[StreamSub]*fold{}}
	inner, err := f.set(subs)
	if err != nil {
		return err
	}
	var innerChanges chan []StreamSub
	if changes != nil {
		innerChanges = make(chan []StreamSub)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case subs, ok := <-changes:
					if !ok {
						return
					}
					inner, err := f.set(subs)
					if err != nil {
						cancel(err)
						return
					}
					select {
					case innerChanges <- inner:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}
	err = d.Connector.Stream(ctx, inner, innerChanges, f)
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return cause //nolint:wrapcheck // the fold's own error
	}
	return err //nolint:wrapcheck // the connector's own error
}

// folder routes a stream's updates to the series built from them.
type folder struct {
	d      *deriving
	ctx    context.Context
	cancel context.CancelCauseFunc
	sink   StreamSink
	have   []Timeframe

	mu     sync.Mutex
	routes map[StreamSub][]StreamSub // base series to the series wanted from it
	folds  map[StreamSub]*fold       // by derived series
}

// fold is a derived series' bar so far: the closed base bars of its bucket.
type fold struct {
	bar    CandleUpdate
	parts  bool  // whether bar holds a closed part
	last   int64 // open time of the newest closed part
	seeded bool
}

// set routes subs and returns the base series to stream.
func (f *folder) set(subs []StreamSub) ([]StreamSub, error) {
	routes := map[StreamSub][]StreamSub{}
	var inner []StreamSub
	for _, s := range subs {
		b, ok := base(f.have, s.TF)
		if !ok {
			return nil, fmt.Errorf("stream %s %v: no timeframe to build it from", s.Symbol, s.TF)
		}
		bs := StreamSub{Symbol: s.Symbol, TF: b}
		if _, ok := routes[bs]; !ok {
			inner = append(inner, bs)
		}
		routes[bs] = append(routes[bs], s)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes = routes
	for s := range f.folds {
		if !slices.Contains(subs, s) {
			delete(f.folds, s)
		}
	}
	return inner, nil
}

// Candle implements StreamSink.
func (f *folder) Candle(u CandleUpdate) {
	f.mu.Lock()
	targets := f.routes[u.Sub]
	f.mu.Unlock()
	for _, s := range targets {
		if s == u.Sub {
			f.sink.Candle(u)
			continue
		}
		f.mu.Lock()
		st := f.folds[s]
		if st == nil {
			st = &fold{}
			f.folds[s] = st
		}
		f.mu.Unlock()
		if err := f.add(st, s, u); err != nil {
			f.cancel(err)
			return
		}
	}
}

// add folds a base update into s's bar and sends the derived updates.
func (f *folder) add(st *fold, s StreamSub, u CandleUpdate) error {
	open := barOpen(time.UnixMilli(u.T), s.TF, f.d.session).UnixMilli()
	switch {
	case st.seeded && open < st.bar.T, u.Closed && u.T <= st.last:
		return nil
	case st.seeded && open > st.bar.T:
		if st.parts && !st.bar.Closed {
			st.bar.Closed = true
			f.sink.Candle(st.bar)
		}
		*st = fold{seeded: true, bar: CandleUpdate{Sub: s, T: open}}
	case !st.seeded:
		*st = fold{seeded: true, bar: CandleUpdate{Sub: s, T: open}}
		if err := f.seed(st, s, u); err != nil {
			return fmt.Errorf("stream %s %v: load the bars so far: %w", s.Symbol, s.TF, err)
		}
	}
	if st.bar.Closed {
		return nil
	}
	if !u.Closed {
		f.sink.Candle(merge(st.bar, st.parts, u))
		return nil
	}
	st.add(u)
	st.bar.Closed = barClose(time.UnixMilli(u.T), u.Sub.TF, f.d.session).Equal(barClose(time.UnixMilli(open), s.TF, f.d.session))
	f.sink.Candle(st.bar)
	return nil
}

// seed folds the closed bars of s's bucket that open before u. Each finer
// timeframe fetches only what the coarser ones cannot, so a month takes a
// few requests rather than its minutes.
func (f *folder) seed(st *fold, s StreamSub, u CandleUpdate) error {
	native := f.d.Info().NativeTimeframes
	from, level := st.bar.T, s.TF
	for tf := s.TF - 1; tf >= TF1m && from < u.T; tf-- {
		if !slices.Contains(native, tf) || !nests(tf, level) {
			continue
		}
		level = tf
		to := barOpen(time.UnixMilli(u.T), tf, f.d.session).UnixMilli()
		if to <= from {
			continue
		}
		cs, err := f.d.Connector.History(f.ctx, HistoryRequest{Symbol: s.Symbol, TF: tf, From: from, To: to})
		if err != nil {
			return err //nolint:wrapcheck // the caller adds the series
		}
		for _, c := range cs {
			st.add(CandleUpdate{T: c.T, O: c.O, H: c.H, L: c.L, C: c.C, V: c.V})
		}
		from = to
	}
	if from < u.T {
		return fmt.Errorf("no history timeframe reaches %d", u.T)
	}
	return nil
}

func (st *fold) add(part CandleUpdate) {
	st.bar = merge(st.bar, st.parts, part)
	st.parts, st.last = true, part.T
}

// merge folds part into bar after the parts bar holds, if it has any, in the
// order History folds them.
func merge(bar CandleUpdate, parts bool, part CandleUpdate) CandleUpdate {
	if !parts {
		bar.O, bar.H, bar.L = part.O, part.H, part.L
	}
	bar.H, bar.L, bar.C, bar.V = max(bar.H, part.H), min(bar.L, part.L), part.C, bar.V+part.V
	return bar
}
