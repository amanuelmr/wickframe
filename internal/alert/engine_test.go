// SPDX-License-Identifier: AGPL-3.0-only

package alert_test

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/session"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

const (
	minute = int64(60_000)
	t0     = int64(1_767_225_600_000)
)

var demo = marketdata.Instrument{ID: 1, Source: "fake", Symbol: "DEMO"}

// fakeMarket holds the stored closed bars of fake:DEMO 1m.
type fakeMarket struct {
	mu      sync.Mutex
	bars    []marketdata.Candle
	session string // fake:DEMO's, 24x7 unless set
}

func (f *fakeMarket) Instrument(context.Context, string) (marketdata.Instrument, error) {
	in := demo
	in.Session = f.session
	return in, nil
}

func (f *fakeMarket) Closed(_ context.Context, r marketdata.CandleRange) ([]marketdata.Candle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []marketdata.Candle
	for _, c := range f.bars {
		if c.T >= r.From && c.T < r.To {
			out = append(out, c)
		}
	}
	if len(out) > r.Limit {
		out = out[len(out)-r.Limit:]
	}
	return out, nil
}

func (f *fakeMarket) Acquire(marketdata.Instrument, marketdata.Timeframe) func() { return func() {} }

func (f *fakeMarket) store(t int64, c float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bars = append(f.bars, marketdata.Candle{InstrumentID: demo.ID, TF: marketdata.TF1m, T: t, O: c, H: c, L: c, C: c})
	slices.SortFunc(f.bars, func(a, b marketdata.Candle) int { return int(a.T - b.T) })
}

// fakeIndicators gives every indicator the value at each bar from values,
// NaN where it has none, as while warming up. A forming tick of a bar in gone
// has no value, as for the cache once it has closed that bar.
type fakeIndicators struct {
	values map[int64]float64
	gone   map[int64]bool
}

func (f fakeIndicators) Acquire(context.Context, marketdata.Instrument, marketdata.Timeframe, string, map[string]any) (alert.IndicatorHandle, error) {
	return f, nil
}

func (f fakeIndicators) Value(_ context.Context, u marketdata.CandleUpdate) (indicator.Output, bool) {
	var out indicator.Output
	if !u.Closed && f.gone[u.T] {
		return out, false
	}
	for i := range out {
		out[i] = math.NaN()
	}
	if v, ok := f.values[u.T]; ok {
		out[0] = v
	}
	return out, true
}

func (f fakeIndicators) Backfilled(context.Context, marketdata.Gap) error { return nil }
func (f fakeIndicators) Release()                                         {}

type noMetrics struct{}

func (noMetrics) Active(int)                             {}
func (noMetrics) Evaluated(time.Duration, time.Duration) {}
func (noMetrics) Fired(alert.Policy, bool)               {}

// harness is an engine on fake:DEMO 1m, fed through the bus.
type harness struct {
	t       *testing.T
	repo    *memRepo
	market  *fakeMarket
	inds    fakeIndicators
	candles *bus.Hub[marketdata.CandleUpdate]
	gaps    *bus.Hub[marketdata.Gap]
	clk     *clock.Fake
	owner   id.ID
	// drawings, if set, is what the engine checks alerts on drawings with,
	// and stale gets the owners it reports drifted.
	drawings *fakeDrawings
	stale    []id.ID
}

func newHarness(t *testing.T) *harness {
	return &harness{
		t: t, repo: newMemRepo(), market: &fakeMarket{}, inds: fakeIndicators{values: map[int64]float64{}, gone: map[int64]bool{}},
		candles: bus.New[marketdata.CandleUpdate](), gaps: bus.New[marketdata.Gap](),
		clk: clock.NewFake(time.UnixMilli(t0)), owner: id.New(time.UnixMilli(t0)),
	}
}

// add stores an enabled alert on fake:DEMO 1m.
func (h *harness) add(policy alert.Policy, c alert.Condition) alert.Alert {
	h.t.Helper()
	a := alert.Alert{
		ID: id.New(h.clk.Now()), Name: "a", Instrument: "fake:DEMO", TF: marketdata.TF1m, Condition: c, Policy: policy,
		Enabled: true, Version: 1,
	}
	if policy == alert.EveryTime {
		a.Rearm = alert.MinRearm
	}
	if err := h.repo.CreateAlert(h.t.Context(), h.owner, a); err != nil {
		h.t.Fatal(err)
	}
	return a
}

// start runs an engine until the test ends, and waits for its workers to
// subscribe.
func (h *harness) start() *alert.Engine {
	e, _ := h.run()
	return e
}

// run starts an engine as start does, and returns a func that stops it.
func (h *harness) run() (*alert.Engine, func()) {
	cfg := alert.EngineConfig{
		Repo: h.repo, Market: h.market, Indicators: h.inds, Candles: h.candles, Gaps: h.gaps,
		Metrics: noMetrics{}, Clock: h.clk, Log: slog.New(slog.DiscardHandler),
		Stale: func(owner id.ID) { h.stale = append(h.stale, owner) },
	}
	if h.drawings != nil {
		cfg.Drawings = h.drawings
	}
	e := alert.NewEngine(cfg)
	ctx, cancel := context.WithCancel(h.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = e.Run(ctx)
	}()
	stop := sync.OnceFunc(func() { cancel(); <-done })
	h.t.Cleanup(stop)
	synctest.Wait()
	return e, stop
}

// tick publishes a forming update of the bar opening at t.
func (h *harness) tick(t int64, c float64) {
	h.candles.PublishConflatable(marketdata.CandleTopic(demo.ID, marketdata.TF1m), h.update(t, c, false))
	synctest.Wait()
}

// close stores and publishes the closed bar opening at t.
func (h *harness) close(t int64, c float64) {
	h.market.store(t, c)
	h.candles.Publish(marketdata.CandleTopic(demo.ID, marketdata.TF1m), h.update(t, c, true))
	synctest.Wait()
}

func (h *harness) update(t int64, c float64, closed bool) marketdata.CandleUpdate {
	return marketdata.CandleUpdate{
		InstrumentID: demo.ID, Sub: marketdata.StreamSub{Symbol: "DEMO", TF: marketdata.TF1m},
		T: t, O: c, H: c, L: c, C: c, Closed: closed,
	}
}

// firings returns the bars the alert fired on, with "late" for late ones.
func (h *harness) firings(a alert.Alert) []string {
	var out []string
	for _, e := range h.repo.fired() {
		if e.Alert == a.ID {
			s := time.UnixMilli(e.BarT).UTC().Format("15:04")
			if e.Late {
				s += " late"
			}
			out = append(out, s)
		}
	}
	return out
}

func price() alert.Operand { return alert.Operand{Kind: alert.Price} }

func level(v float64) *alert.Operand { return &alert.Operand{Kind: alert.Value, Value: v} }

func TestTheEngineFiresOnLiveUpdatesWithoutABrowser_FRALERT09(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		perBar := h.add(alert.OncePerBar, alert.Condition{Op: alert.CrossesAbove, A: price(), B: level(100)})
		onClose := h.add(alert.OncePerBarClose, alert.Condition{Op: alert.GreaterThan, A: price(), B: level(100)})
		h.start()
		h.tick(t0, 99)
		h.tick(t0, 101) // crosses
		h.tick(t0, 99)
		h.tick(t0, 102) // crosses again in the same bar
		h.close(t0, 99)
		h.tick(t0+minute, 101) // crosses in the next bar
		h.close(t0+minute, 101)
		if got := h.firings(perBar); !slices.Equal(got, []string{"00:00", "00:01"}) {
			t.Errorf("once_per_bar fired on %q, want 00:00 and 00:01", got)
		}
		if got := h.firings(onClose); !slices.Equal(got, []string{"00:01"}) {
			t.Errorf("once_per_bar_close fired on %q, want 00:01", got)
		}
		if n := len(h.repo.outbox); n != 3 {
			t.Errorf("%d outbox rows, want one for each of the 3 firings", n)
		}
	})
}

func TestAnIndicatorConditionUsesTheIndicatorsValueAtEachBar_FRALERT02(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.inds.values[t0+minute], h.inds.values[t0+2*minute], h.inds.values[t0+3*minute] = 65, 70, 72
		rsi := alert.Operand{Kind: alert.Indicator, Indicator: "rsi", Params: map[string]any{"length": 14}, Output: "rsi"}
		a := h.add(alert.OncePerBarClose, alert.Condition{Op: alert.CrossesAbove, A: rsi, B: level(70)})
		h.start()
		for i, c := range []float64{1, 1, 1, 1} { // bar 0 is warming up: no value
			h.close(t0+int64(i)*minute, c)
		}
		if got := h.firings(a); !slices.Equal(got, []string{"00:03"}) {
			t.Errorf("RSI crossing 70 fired on %q, want 00:03 (70 then 72; a touch at 70 then above)", got)
		}
		if e := h.repo.fired(); len(e) != 1 || e[0].Values.A != 72 || e[0].Values.B != 70 {
			t.Errorf("event values = %+v, want RSI 72 against 70", e)
		}
	})
}

func TestAFiringIsNotLostOrRepeatedWhenItsCommitFailsOrTheEngineRestarts_QS4(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		a := h.add(alert.OncePerBarClose, alert.Condition{Op: alert.CrossesAbove, A: price(), B: level(100)})
		h.start()
		h.close(t0, 99)
		// The firing's transaction fails, as a crash in it would: nothing of it
		// is stored, and the worker starts again from what is.
		h.repo.mu.Lock()
		h.repo.failCommits = 1
		h.repo.mu.Unlock()
		h.close(t0+minute, 101)
		if got := h.firings(a); len(got) != 0 {
			t.Fatalf("fired %q on a commit that failed", got)
		}
		time.Sleep(2 * time.Second) // the restart delay
		synctest.Wait()
		if got := h.firings(a); !slices.Equal(got, []string{"00:01 late"}) {
			t.Fatalf("after the restart, fired on %q, want 00:01 once, late as it was evaluated from storage", got)
		}
		// The bar arrives again, and a second engine starts on the same store.
		h.close(t0+minute, 101)
		h.start()
		h.close(t0+2*minute, 102)
		if got := h.firings(a); !slices.Equal(got, []string{"00:01 late"}) {
			t.Errorf("after a replay and a second engine, fired on %q, want only the one firing", got)
		}
		if n := len(h.repo.outbox); n != 1 {
			t.Errorf("%d outbox rows, want 1", n)
		}
	})
}

func TestBarsBackfilledAfterAnOutageAreEvaluatedInOrderAndMarkedLate_QS3(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		cross := h.add(alert.OncePerBarClose, alert.Condition{Op: alert.CrossesAbove, A: price(), B: level(100)})
		above := h.add(alert.OncePerBar, alert.Condition{Op: alert.GreaterThan, A: price(), B: level(100)})
		h.start()
		h.close(t0, 99)
		// The stream comes back at 00:03, after missing 00:01 and 00:02.
		resumed := h.update(t0+3*minute, 102, true)
		resumed.Resumed, resumed.After = true, t0
		h.market.store(t0+3*minute, 102)
		h.candles.Publish(marketdata.CandleTopic(demo.ID, marketdata.TF1m), resumed)
		synctest.Wait()
		if got := h.firings(above); len(got) != 0 {
			t.Fatalf("fired %q before the gap was backfilled", got)
		}
		h.market.store(t0+minute, 99.5)
		h.market.store(t0+2*minute, 101)
		h.gaps.Publish(marketdata.CandleTopic(demo.ID, marketdata.TF1m), marketdata.Gap{
			Series: marketdata.Series{InstrumentID: demo.ID, TF: marketdata.TF1m}, Range: marketdata.Range{From: t0 + minute, To: t0 + 3*minute},
			Status: marketdata.GapBackfilled,
		})
		synctest.Wait()
		if got := h.firings(cross); !slices.Equal(got, []string{"00:02 late"}) {
			t.Errorf("the cross fired on %q, want 00:02, late", got)
		}
		if got := h.firings(above); !slices.Equal(got, []string{"00:02 late", "00:03"}) {
			t.Errorf("above 100 fired on %q, want 00:02 late, then 00:03 live", got)
		}
	})
}

func TestWithoutABackfillTheHeldUpdatesGoOnAfterAWhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		above := h.add(alert.OncePerBar, alert.Condition{Op: alert.GreaterThan, A: price(), B: level(100)})
		h.start()
		h.close(t0, 99)
		resumed := h.update(t0+3*minute, 102, true)
		resumed.Resumed, resumed.After = true, t0
		h.candles.Publish(marketdata.CandleTopic(demo.ID, marketdata.TF1m), resumed)
		synctest.Wait()
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		if got := h.firings(above); !slices.Equal(got, []string{"00:03"}) {
			t.Errorf("fired on %q, want 00:03 once no backfill came", got)
		}
	})
}

func TestAStockAlertNeitherHoldsNorFiresLateOverAWeekend_FRDATA11(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.market.session = session.USEquities
		above := h.add(alert.OncePerBar, alert.Condition{Op: alert.GreaterThan, A: price(), B: level(100)})
		h.start()
		friday := time.Date(2026, 12, 18, 20, 59, 0, 0, time.UTC).UnixMilli() // 15:59 New York
		monday := time.Date(2026, 12, 21, 14, 30, 0, 0, time.UTC).UnixMilli()
		h.close(friday, 99)
		// The stream restarted over the weekend; its first bar is Monday's open.
		resumed := h.update(monday, 102, true)
		resumed.Resumed, resumed.After = true, friday
		h.market.store(monday, 102)
		h.candles.Publish(marketdata.CandleTopic(demo.ID, marketdata.TF1m), resumed)
		synctest.Wait()
		if got := h.firings(above); !slices.Equal(got, []string{"14:30"}) {
			t.Errorf("fired on %q, want 14:30 at once, not late", got)
		}
	})
}

func TestPausedAndExpiredAlertsStopFiring_FRALERT05(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		paused := h.add(alert.OncePerBar, alert.Condition{Op: alert.GreaterThan, A: price(), B: level(100)})
		expiring := h.add(alert.OncePerBar, alert.Condition{Op: alert.GreaterThan, A: price(), B: level(100)})
		h.repo.mu.Lock()
		o := h.repo.alerts[expiring.ID]
		o.ExpiresAt = t0 + 90_000
		h.repo.alerts[expiring.ID] = o
		h.repo.mu.Unlock()
		e := h.start()
		h.close(t0, 101)
		h.repo.mu.Lock()
		o = h.repo.alerts[paused.ID]
		o.Enabled = false
		h.repo.alerts[paused.ID] = o
		h.repo.mu.Unlock()
		e.Changed(paused.ID)
		h.clk.Advance(2 * time.Minute)
		h.close(t0+minute, 102)
		if got := h.firings(paused); !slices.Equal(got, []string{"00:00"}) {
			t.Errorf("the paused alert fired on %q, want only 00:00", got)
		}
		if got := h.firings(expiring); !slices.Equal(got, []string{"00:00"}) {
			t.Errorf("the expired alert fired on %q, want only 00:00", got)
		}
		if o, _ := h.repo.OwnedAlert(t.Context(), expiring.ID); o.Enabled {
			t.Error("the expired alert is still enabled")
		}
	})
}

func TestAMoveIsMeasuredFromTheCloseBarsBack_FRALERT01(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.market.store(t0, 100)
		h.market.store(t0+minute, 101)
		a := h.add(alert.OncePerBar, alert.Condition{Op: alert.MovesUp, A: price(), Percent: 5, Bars: 2})
		h.start()
		h.tick(t0+2*minute, 104.9) // 4.9% on the close two bars back
		h.tick(t0+2*minute, 105)   // 5%
		h.close(t0+2*minute, 106)
		h.close(t0+3*minute, 106) // 106 on 101: 4.95%
		if got := h.firings(a); !slices.Equal(got, []string{"00:02"}) {
			t.Errorf("moves up 5%% in 2 bars fired on %q, want 00:02", got)
		}
	})
}

func TestAMoveAfterARestartIsMeasuredFromTheLastEvaluatedClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		a := h.add(alert.OncePerBarClose, alert.Condition{Op: alert.MovesUp, A: price(), Percent: 5, Bars: 1})
		_, stop := h.run()
		h.close(t0, 100)
		stop()
		for i := int64(1); i <= 3; i++ { // while the server was stopped
			h.market.store(t0+i*minute, 106)
		}
		h.start()
		if got := h.firings(a); !slices.Equal(got, []string{"00:01 late"}) {
			t.Errorf("moving up 5%% in a bar fired on %q, want 00:01 (106 on 100), late", got)
		}
	})
}

func TestATickAnIndicatorHasNoValueForChangesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.inds.values[t0] = 100
		sma := &alert.Operand{Kind: alert.Indicator, Indicator: "sma", Params: map[string]any{"length": 20}, Output: "sma"}
		a := h.add(alert.OncePerBar, alert.Condition{Op: alert.CrossesAbove, A: price(), B: sma})
		h.start()
		h.tick(t0, 99)
		h.inds.gone[t0] = true // the cache closed the bar before the worker saw it close
		h.tick(t0, 99.5)
		h.close(t0, 101)
		if got := h.firings(a); !slices.Equal(got, []string{"00:00"}) {
			t.Errorf("crossing above the SMA fired on %q, want 00:00, from the tick at 99", got)
		}
	})
}

// line is a line operand from 100 at 00:00, rising a point a minute.
func line() *alert.Operand {
	return &alert.Operand{Kind: alert.Line, Line: []alert.Point{{T: t0, P: 100}, {T: t0 + 10*minute, P: 110}}}
}

func TestAPriceCrossingATrendLineFires_FRALERT03(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		a := h.add(alert.OncePerBarClose, alert.Condition{Op: alert.CrossesAbove, A: price(), B: line()})
		h.start()
		h.close(t0-minute, 120) // before the line starts
		h.close(t0, 99)
		h.close(t0+minute, 100.5) // the line is at 101
		h.close(t0+2*minute, 102.5)
		if got := h.firings(a); !slices.Equal(got, []string{"00:02"}) {
			t.Errorf("crossing above the line fired on %q, want 00:02, where 102.5 passed 102", got)
		}
	})
}

func TestARectangleFiresOnEnteringItsBand_FRALERT03(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		c := alert.Condition{Op: alert.EntersChannel, A: price()}
		if err := c.Draw(alert.Shape{Tool: "rectangle", Points: []alert.Point{{T: t0 + 2*minute, P: 105}, {T: t0, P: 100}}}); err != nil {
			t.Fatal(err)
		}
		a := h.add(alert.OncePerBarClose, c)
		h.start()
		h.close(t0, 99)
		h.close(t0+minute, 106)
		h.close(t0+5*minute, 104) // past the rectangle's right edge
		if got := h.firings(a); !slices.Equal(got, []string{"00:05"}) {
			t.Errorf("entering the rectangle fired on %q, want 00:05", got)
		}
	})
}

func TestMovingTheDrawingWhileItsEvaluationCommitsStartsItOver_FRALERT03(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		layout, drawing := id.New(h.clk.Now()), id.New(h.clk.Now())
		c := alert.Condition{Op: alert.CrossesAbove, A: price(), B: level(100), Drawing: &alert.DrawingRef{Layout: layout, ID: drawing}}
		a := h.add(alert.OncePerBar, c)
		e := h.start()
		svc := alert.NewService(h.repo, h.clk, e.Changed)
		h.tick(t0, 99)
		// The tick at 101 crosses 100, but the line moves to 110 as its
		// firing commits.
		h.repo.beforeCommit = func() {
			h.repo.beforeCommit = nil
			moved := map[id.ID]*alert.Shape{drawing: {Tool: "horizontal_line", Points: []alert.Point{{T: t0, P: 110}}}}
			if err := svc.Redraw(t.Context(), h.owner, layout, moved); err != nil {
				t.Error(err)
			}
		}
		h.tick(t0, 101)
		synctest.Wait()
		h.tick(t0, 109)
		h.tick(t0, 111)
		if got := h.firings(a); !slices.Equal(got, []string{"00:00"}) || h.repo.fired()[0].Values.B != 110 {
			t.Errorf("fired on %q with %v, want once at 00:00, crossing the moved line at 110", got, h.repo.fired())
		}
		if err := svc.Redraw(t.Context(), h.owner, id.New(h.clk.Now()), nil); err != nil {
			t.Fatal(err)
		}
		if err := svc.Redraw(t.Context(), h.owner, layout, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := h.repo.OwnedAlert(t.Context(), a.ID); !errors.Is(err, alert.ErrNotFound) {
			t.Errorf("the alert on a drawing of a deleted layout is still there: %v", err)
		}
	})
}

func TestARenameKeepsTheStateNotYetStored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		a := h.add(alert.OncePerBar, alert.Condition{Op: alert.CrossesAbove, A: price(), B: level(100)})
		e := h.start()
		h.tick(t0, 101) // stored, as the first evaluation
		h.tick(t0, 99)  // not stored yet: a checkpoint is less than 5 s away
		renamed := a
		renamed.Name = "renamed"
		if _, err := alert.NewService(h.repo, h.clk, e.Changed).Update(t.Context(), h.owner, a.ID, 1, renamed); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		h.tick(t0, 101)
		if got := h.firings(a); !slices.Equal(got, []string{"00:00"}) {
			t.Errorf("fired on %q, want 00:00, crossing from the tick at 99 before the rename", got)
		}
	})
}

// resume sends a resumed stream's first bar, at 00:03 after 00:00, with
// 00:01 and 00:02 missed.
func (h *harness) resume(c float64) {
	u := h.update(t0+3*minute, c, true)
	u.Resumed, u.After = true, t0
	h.market.store(u.T, c)
	h.candles.Publish(marketdata.CandleTopic(demo.ID, marketdata.TF1m), u)
	synctest.Wait()
}

// backfill stores bars and sends the gap notice for [from, to).
func (h *harness) backfill(from, to int64, closes ...float64) {
	for i, c := range closes {
		h.market.store(from+int64(i)*minute, c)
	}
	h.gaps.Publish(marketdata.CandleTopic(demo.ID, marketdata.TF1m), marketdata.Gap{
		Series: marketdata.Series{InstrumentID: demo.ID, TF: marketdata.TF1m}, Range: marketdata.Range{From: from, To: to},
		Status: marketdata.GapBackfilled,
	})
	synctest.Wait()
}

func TestBarsBackfilledAfterTheHoldEndsAreStillEvaluatedLate_A5(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		above := h.add(alert.OncePerBar, alert.Condition{Op: alert.GreaterThan, A: price(), B: level(100)})
		h.start()
		h.close(t0, 99)
		h.resume(102)
		time.Sleep(3 * time.Minute) // the hold ends without a backfill
		synctest.Wait()
		h.backfill(t0+minute, t0+3*minute, 99.5, 101)
		if got := h.firings(above); !slices.Equal(got, []string{"00:03", "00:02 late"}) {
			t.Errorf("fired on %q, want 00:03 live, then 00:02, backfilled after the hold, late", got)
		}
	})
}

func TestABarStoredBeforeTheHoldEndsFiresOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		above := h.add(alert.OncePerBar, alert.Condition{Op: alert.GreaterThan, A: price(), B: level(100)})
		h.start()
		h.close(t0, 99)
		h.market.store(t0+minute, 101) // backfilled in part when the hold ends
		h.resume(99)
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		h.backfill(t0+minute, t0+3*minute, 101, 102)
		if got := h.firings(above); !slices.Equal(got, []string{"00:01 late", "00:02 late"}) {
			t.Errorf("fired on %q, want 00:01 at the hold's end and 00:02 at the notice, once each", got)
		}
	})
}

func TestAnUnrecoverableGapsBarsAreNotEvaluated(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		above := h.add(alert.OncePerBar, alert.Condition{Op: alert.GreaterThan, A: price(), B: level(100)})
		h.start()
		h.close(t0, 99)
		h.resume(99)
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		h.market.store(t0+minute, 101)
		h.gaps.Publish(marketdata.CandleTopic(demo.ID, marketdata.TF1m), marketdata.Gap{
			Series: marketdata.Series{InstrumentID: demo.ID, TF: marketdata.TF1m}, Range: marketdata.Range{From: t0 + minute, To: t0 + 3*minute},
			Status: marketdata.GapUnrecoverable,
		})
		synctest.Wait()
		if got := h.firings(above); len(got) != 0 {
			t.Errorf("fired on %q, want nothing for a gap reported unrecoverable", got)
		}
	})
}

func TestOnlyTheHeldGapsNoticeEndsTheHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		above := h.add(alert.OncePerBar, alert.Condition{Op: alert.GreaterThan, A: price(), B: level(100)})
		h.start()
		h.close(t0, 99)
		h.resume(102)
		h.backfill(t0-10*minute, t0-5*minute) // an older gap of the series
		if got := h.firings(above); len(got) != 0 {
			t.Fatalf("fired on %q at another gap's notice, want the hold kept", got)
		}
		h.backfill(t0+minute, t0+3*minute, 99.5, 101)
		if got := h.firings(above); !slices.Equal(got, []string{"00:02 late", "00:03"}) {
			t.Errorf("fired on %q, want 00:02 late, then 00:03", got)
		}
	})
}

func TestAStopLongerThanAPageOfBarsIsEvaluatedWhole(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		a := h.add(alert.OncePerBarClose, alert.Condition{Op: alert.GreaterThan, A: price(), B: level(100)})
		_, stop := h.run()
		h.close(t0, 99)
		stop()
		const missed = 2500
		for i := int64(1); i <= missed; i++ {
			h.market.store(t0+i*minute, 101)
		}
		h.start()
		if got := h.firings(a); len(got) != missed || got[0] != "00:01 late" {
			t.Errorf("fired on %d bars from %q, want all %d from 00:01, late", len(got), got[:min(1, len(got))], missed)
		}
	})
}

// fakeDrawings holds drawings' shapes by id; a drawing not there is gone.
type fakeDrawings struct {
	mu     sync.Mutex
	shapes map[id.ID]alert.Shape
}

func (f *fakeDrawings) Shape(_ context.Context, _, _, drawing id.ID, _ string) (alert.Shape, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.shapes[drawing]
	if !ok {
		return alert.Shape{}, alert.ErrNotFound
	}
	return s, nil
}

func horizontal(p float64) alert.Shape {
	return alert.Shape{Tool: "horizontal_line", Points: []alert.Point{{T: t0, P: p}}}
}

// onDrawing adds an alert crossing above a horizontal line at 100, held by
// h.drawings, which it returns with the drawing's layout and id.
func (h *harness) onDrawing(policy alert.Policy) (a alert.Alert, layout, drawing id.ID) {
	layout, drawing = id.New(h.clk.Now()), id.New(h.clk.Now())
	h.drawings = &fakeDrawings{shapes: map[id.ID]alert.Shape{drawing: horizontal(100)}}
	c := alert.Condition{Op: alert.CrossesAbove, A: price(), Drawing: &alert.DrawingRef{Layout: layout, ID: drawing}}
	if err := c.Draw(horizontal(100)); err != nil {
		h.t.Fatal(err)
	}
	return h.add(policy, c), layout, drawing
}

func TestAnAlertEditedAsItsDrawingMovesEndsOnTheMovedDrawing_FRALERT03(t *testing.T) {
	h := newHarness(t)
	a, layout, drawing := h.onDrawing(alert.OncePerBar)
	svc := alert.NewService(h.repo, h.clk, func(id.ID) {})
	// The user renames the alert just as the drawing's move redraws it.
	h.repo.beforeUpdate = func() {
		h.repo.beforeUpdate = nil
		renamed := a
		renamed.Name = "renamed"
		if _, err := svc.Update(t.Context(), h.owner, a.ID, a.Version, renamed); err != nil {
			t.Error(err)
		}
	}
	moved := horizontal(110)
	if err := svc.Redraw(t.Context(), h.owner, layout, map[id.ID]*alert.Shape{drawing: &moved}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Alert(t.Context(), h.owner, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "renamed" || got.Condition.B.Value != 110 {
		t.Errorf("got %q comparing with %v, want the rename kept and the moved line at 110", got.Name, got.Condition.B.Value)
	}
}

func TestAnAlertOnADrawingDeletedWhileRedrawFailedNeverFiresAndIsDeleted_FRALERT03(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		a, layout, drawing := h.onDrawing(alert.OncePerBar)
		e := h.start()
		svc := alert.NewService(h.repo, h.clk, e.Changed)
		h.drawings.mu.Lock()
		delete(h.drawings.shapes, drawing)
		h.drawings.mu.Unlock()
		h.repo.failWrites = 1
		if err := svc.Redraw(t.Context(), h.owner, layout, map[id.ID]*alert.Shape{drawing: nil}); err == nil {
			t.Fatal("Redraw did not fail")
		}
		h.tick(t0, 99)
		h.tick(t0, 101)
		if got := h.firings(a); len(got) != 0 || !slices.Equal(h.stale, []id.ID{h.owner}) {
			t.Errorf("the orphaned alert fired on %q and reported %v as drifted, want no firing and its owner", got, h.stale)
		}
		// The first pass fails as well; the next, after a second, deletes it.
		h.repo.failWrites = 1
		r := alert.NewReconciler(svc, h.drawings, slog.New(slog.DiscardHandler))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() { _ = r.Run(ctx) }()
		synctest.Wait()
		if _, err := h.repo.OwnedAlert(t.Context(), a.ID); err != nil {
			t.Fatalf("the alert is gone before the retry: %v", err)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if _, err := h.repo.OwnedAlert(t.Context(), a.ID); !errors.Is(err, alert.ErrNotFound) {
			t.Errorf("the alert on the deleted drawing is still there: %v", err)
		}
	})
}

func TestAnAlertOnADrawingMovedWhileRedrawFailedFollowsItOnceReconciled_FRALERT03(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		a, layout, drawing := h.onDrawing(alert.OncePerBar)
		e := h.start()
		svc := alert.NewService(h.repo, h.clk, e.Changed)
		moved := horizontal(110)
		h.drawings.mu.Lock()
		h.drawings.shapes[drawing] = moved
		h.drawings.mu.Unlock()
		h.repo.failWrites = 1
		if err := svc.Redraw(t.Context(), h.owner, layout, map[id.ID]*alert.Shape{drawing: &moved}); err == nil {
			t.Fatal("Redraw did not fail")
		}
		h.tick(t0, 99)
		h.tick(t0, 101) // crosses the old line at 100, which is no longer drawn
		for range 2 {
			if err := svc.Reconcile(t.Context(), h.drawings, id.ID{}); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		h.tick(t0+minute, 109)
		h.tick(t0+minute, 111)
		if got := h.firings(a); !slices.Equal(got, []string{"00:01"}) || h.repo.fired()[0].Values.B != 110 {
			t.Errorf("fired on %q with %v, want once at 00:01, crossing the moved line at 110", got, h.repo.fired())
		}
	})
}
