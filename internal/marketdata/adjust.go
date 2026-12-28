// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// ActionSource is a connector that provides corporate actions.
type ActionSource interface {
	// CorporateActions returns the splits and cash dividends of a symbol.
	CorporateActions(ctx context.Context, symbol string) ([]CorporateAction, error)
}

// How often an instrument's actions are fetched again from a source that
// provides them, and tried again after a failure.
const (
	actionsRefresh = 12 * time.Hour
	actionsRetry   = 10 * time.Minute
)

// Adjuster adjusts bars for corporate actions as they are read
// (04-market-data §9), so stored bars stay as the source sent them. It
// fetches an instrument's actions from its source when the source provides
// them and adjusted bars are read.
type Adjuster struct {
	actions    CorporateActionRepository
	candles    CandleRepository
	connectors Connectors
	clk        clock.Clock
	log        *slog.Logger

	mu      sync.Mutex
	fetched map[int32]time.Time // when an instrument's actions may be fetched again
	closes  map[closeKey]float64
	version atomic.Int64
}

// closeKey is a series and an ex-date, whose close before it a dividend's
// factor takes; it is 0 when the series has no bar before it.
type closeKey struct {
	s Series
	t int64
}

// NewAdjuster returns an Adjuster.
func NewAdjuster(actions CorporateActionRepository, candles CandleRepository, connectors Connectors, clk clock.Clock, log *slog.Logger) *Adjuster {
	return &Adjuster{actions: actions, candles: candles, connectors: connectors, clk: clk, log: log, fetched: map[int32]time.Time{}, closes: map[closeKey]float64{}}
}

// Version changes whenever stored actions change, which changes what
// adjusted bars read before would be now.
func (a *Adjuster) Version() int64 { return a.version.Load() }

// Replace stores an instrument's actions, merging those of one ex-date and
// kind.
func (a *Adjuster) Replace(ctx context.Context, in Instrument, as []CorporateAction) error {
	if err := a.actions.ReplaceCorporateActions(ctx, in.ID, Merge(as)); err != nil {
		return fmt.Errorf("replace corporate actions: %w", err)
	}
	a.version.Add(1)
	return nil
}

// Actions returns an instrument's actions, first fetching them from its
// source if that provides them and they are due. A failed fetch is logged
// and the stored actions returned.
func (a *Adjuster) Actions(ctx context.Context, in Instrument) ([]CorporateAction, error) {
	stored, err := a.actions.CorporateActions(ctx, in.ID)
	if err != nil {
		return nil, fmt.Errorf("corporate actions: %w", err)
	}
	src, ok := a.connectors.Connector(in.Source).(ActionSource)
	now := a.clk.Now()
	a.mu.Lock()
	due := ok && !now.Before(a.fetched[in.ID])
	if due {
		a.fetched[in.ID] = now.Add(actionsRetry)
	}
	a.mu.Unlock()
	if !due {
		return stored, nil
	}
	got, err := src.CorporateActions(ctx, in.Symbol)
	if err != nil {
		a.log.WarnContext(ctx, "fetch corporate actions", "instrument", in.Key(), logx.KeyErr, err)
		return stored, nil
	}
	a.mu.Lock()
	a.fetched[in.ID] = now.Add(actionsRefresh)
	a.mu.Unlock()
	if got = Merge(got); slices.Equal(got, stored) {
		return stored, nil
	}
	if err := a.Replace(ctx, in, got); err != nil {
		return nil, err
	}
	return got, nil
}

// Adjusted is bars as read for an adjustment.
type Adjusted struct {
	Candles []Candle
	// Token names the actions applied; bars read with another token were
	// adjusted for other actions and must not be shown with these.
	Token string
	// Until is the ex-date of the next action to take effect, Unix ms, when
	// the same bars will read adjusted differently; math.MaxInt64 if none.
	Until int64
}

// Adjust adjusts bars of an instrument's timeframe, oldest first, for the
// actions in effect by now: a bar opening before an ex-date, midnight in the
// instrument's time zone, or for daily and longer bars their trading date,
// has its prices divided by the split ratio and its volume multiplied by it,
// and for SplitDividends its prices multiplied by 1 − dividend / the close of
// the series' last stored bar before the ex-date.
// Raw returns them as they are.
func (a *Adjuster) Adjust(ctx context.Context, in Instrument, tf Timeframe, adj Adjustment, bars []Candle) (Adjusted, error) {
	out := Adjusted{Candles: bars, Until: math.MaxInt64}
	if adj == Raw {
		return out, nil
	}
	as, err := a.Actions(ctx, in)
	if err != nil {
		return Adjusted{}, err
	}
	// Daily and longer bars open at UTC midnight of their trading date.
	loc := time.UTC
	if _, intraday := BarLength(tf); intraday {
		if l, err := time.LoadLocation(in.Timezone); err == nil {
			loc = l
		}
	}
	now := a.clk.Now().UnixMilli()
	type factor struct {
		t          int64
		price, vol float64
	}
	var fs []factor
	h := fnv.New64a()
	for _, ca := range as {
		if ca.Kind == Dividend && adj != SplitDividends {
			continue
		}
		day, _ := time.ParseInLocation(time.DateOnly, ca.ExDate, loc) // checked when stored
		t := day.UnixMilli()
		if t > now {
			out.Until = min(out.Until, t)
			continue
		}
		f := factor{t: t, price: 1 / ca.Value, vol: ca.Value}
		if ca.Kind == Dividend {
			prev, err := a.closeBefore(ctx, Series{InstrumentID: in.ID, TF: tf}, t)
			if err != nil {
				return Adjusted{}, err
			}
			if prev <= ca.Value {
				continue
			}
			f = factor{t: t, price: 1 - ca.Value/prev, vol: 1}
		}
		fs = append(fs, f)
		_, _ = fmt.Fprintf(h, "%s %s %v;", ca.ExDate, ca.Kind, ca.Value) // a hash takes every write
	}
	out.Token = fmt.Sprintf("%s:%x", adj, h.Sum64())
	if len(fs) == 0 {
		return out, nil
	}
	out.Candles = make([]Candle, len(bars))
	// Walking back from the newest bar, each ex-date passed scales every older bar.
	price, vol, next := 1.0, 1.0, len(fs)-1
	for i := len(bars) - 1; i >= 0; i-- {
		b := bars[i]
		for ; next >= 0 && b.T < fs[next].t; next-- {
			price, vol = price*fs[next].price, vol*fs[next].vol
		}
		b.O, b.H, b.L, b.C, b.V = b.O*price, b.H*price, b.L*price, b.C*price, b.V*vol
		out.Candles[i] = b
	}
	return out, nil
}

// closeBefore returns the close of a series' last stored bar before t, or 0.
// A bar found is kept, as stored bars that old rarely change.
func (a *Adjuster) closeBefore(ctx context.Context, s Series, t int64) (float64, error) {
	k := closeKey{s, t}
	a.mu.Lock()
	c, ok := a.closes[k]
	a.mu.Unlock()
	if ok {
		return c, nil
	}
	prev, err := a.candles.Candles(ctx, CandleRange{InstrumentID: s.InstrumentID, TF: s.TF, From: 0, To: t, Limit: 1})
	if err != nil || len(prev) == 0 {
		return 0, err //nolint:wrapcheck // the store's own error
	}
	a.mu.Lock()
	a.closes[k] = prev[0].C
	a.mu.Unlock()
	return prev[0].C, nil
}
