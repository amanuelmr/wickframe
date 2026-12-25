// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/race"
)

// perfMarket has the instruments perf<n> with no stored bars, and counts the
// workers that have subscribed: each reads stored bars once it has.
type perfMarket struct{ started chan struct{} }

func (m perfMarket) Instrument(_ context.Context, key string) (marketdata.Instrument, error) {
	var n int32
	if _, err := fmt.Sscanf(key, "fake:PERF%d", &n); err != nil {
		return marketdata.Instrument{}, err
	}
	return marketdata.Instrument{ID: n + 1, Source: "fake", Symbol: fmt.Sprintf("PERF%d", n)}, nil
}

func (m perfMarket) Closed(context.Context, marketdata.CandleRange) ([]marketdata.Candle, error) {
	m.started <- struct{}{}
	return nil, nil
}

func (perfMarket) Acquire(marketdata.Instrument, marketdata.Timeframe) func() { return func() {} }

// perfMetrics times each series' evaluation of a round's bar from when the
// round was published.
type perfMetrics struct {
	mu    sync.Mutex
	start time.Time
	took  []time.Duration
	fired int
	done  chan struct{}
}

func (*perfMetrics) Active(int) {}

func (m *perfMetrics) Evaluated(time.Duration, time.Duration) {
	m.mu.Lock()
	m.took = append(m.took, clock.System{}.Now().Sub(m.start))
	m.mu.Unlock()
	m.done <- struct{}{}
}

func (m *perfMetrics) Fired(alert.Policy, bool) {
	m.mu.Lock()
	m.fired++
	m.mu.Unlock()
}

func TestAlertEvaluationLatency_NFRPERF05(t *testing.T) {
	if race.Enabled {
		t.Skip("under the race detector the timing means nothing and the run outlasts Windows' test timeout; the perf job runs it")
	}
	const (
		series = 20
		alerts = 10_000
		rounds = 30
		budget = time.Second
	)
	store := openStore(t, t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	svc := alert.NewService(store, clock.System{}, func(id.ID) {})
	owner := id.New(clock.System{}.Now())
	for i := range alerts {
		level := &alert.Operand{Kind: alert.Value, Value: 95 + float64(i%11)}
		a := alert.Alert{Name: "a", Instrument: fmt.Sprintf("fake:PERF%d", i%series), TF: marketdata.TF1m, Policy: alert.EveryTime, Rearm: alert.MinRearm}
		switch i % 3 {
		case 0:
			a.Condition = alert.Condition{Op: alert.CrossesAbove, A: alert.Operand{Kind: alert.Price}, B: level}
		case 1:
			a.Condition = alert.Condition{Op: alert.LessThan, A: alert.Operand{Kind: alert.Price}, B: level}
		default:
			a.Condition = alert.Condition{Op: alert.MovesUp, A: alert.Operand{Kind: alert.Price}, Percent: 3, Bars: 5}
		}
		if _, err := svc.Create(t.Context(), owner, a); err != nil {
			t.Fatal(err)
		}
	}
	candles := bus.New[marketdata.CandleUpdate]()
	m := &perfMetrics{done: make(chan struct{}, series)}
	market := perfMarket{started: make(chan struct{}, series)}
	e := alert.NewEngine(alert.EngineConfig{
		Repo: store, Market: market, Candles: candles, Gaps: bus.New[marketdata.Gap](),
		Metrics: m, Clock: clock.System{}, Log: slog.New(slog.DiscardHandler),
	})
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = e.Run(ctx)
	}()
	defer func() { cancel(); <-stopped }()
	for range series {
		<-market.started
	}

	// Every series closes a bar at once, as they do each minute: the worst
	// case, since a closed bar stores every alert's state.
	t0 := clock.System{}.Now().Truncate(time.Minute).UnixMilli()
	for r := range rounds {
		m.mu.Lock()
		m.start = clock.System{}.Now()
		m.mu.Unlock()
		c := 100 + 6*math.Sin(float64(r))
		for s := range series {
			candles.Publish(marketdata.CandleTopic(int32(s+1), marketdata.TF1m), marketdata.CandleUpdate{
				InstrumentID: int32(s + 1), T: t0 + int64(r)*60_000, O: c, H: c, L: c, C: c, Closed: true,
			})
		}
		for range series {
			<-m.done
		}
	}
	took := m.took
	slices.Sort(took)
	p50, p95 := took[len(took)/2], took[len(took)*95/100-1]
	t.Logf("NFR-PERF-05: %d alerts on %d series, %d rounds of closed bars, %d firings; publish to stored evaluation: p50 %v, p95 %v (budget %v)",
		alerts, series, rounds, m.fired, p50, p95, budget)
	if m.fired == 0 {
		t.Error("no alert fired, so no firing was timed")
	}
	if p95 > budget {
		t.Errorf("p95 %v, want at most %v", p95, budget)
	}
}
