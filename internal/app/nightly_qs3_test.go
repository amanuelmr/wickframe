// SPDX-License-Identifier: AGPL-3.0-only

//go:build nightly

package app

import (
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/fake"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// QS3 at scale: 50 alerts through a 10-minute outage. Each missed bar is
// backfilled, the alerts fire on it late, in bar order, and once each.
func TestFiftyAlertsFireLateInOrderOnceEachAfterATenMinuteOutage_QS3(t *testing.T) {
	const missed = 10
	price := func(bar int) float64 { return 99 + 0.1*float64(bar) } // bars 1..10 are missed
	steps := []fake.Step{{Kind: fake.Close, Wait: time.Minute, Price: 99}, {Kind: fake.Disconnect}}
	for bar := 1; bar <= missed; bar++ {
		steps = append(steps, fake.Step{Kind: fake.Miss, Wait: time.Minute, Price: price(bar)})
	}
	steps = append(steps,
		fake.Step{Kind: fake.Close, Wait: time.Minute, Price: price(missed + 1)},
		fake.Step{Kind: fake.Close, Wait: time.Minute, Price: price(missed + 2)},
		fake.Step{Kind: fake.Tick, Wait: time.Hour})

	synctest.Test(t, func(t *testing.T) {
		svc, store := outageRig(t, steps)
		clk := clock.System{}
		owner := id.New(clk.Now())
		add := func(op alert.Op, level float64) alert.Alert {
			a, err := svc.Create(t.Context(), owner, alert.Alert{
				Name: fmt.Sprintf("%s %v", op, level), Instrument: "fake:DEMO", TF: marketdata.TF1m, Policy: alert.OncePerBarClose,
				Condition: alert.Condition{Op: op, A: alert.Operand{Kind: alert.Price}, B: &alert.Operand{Kind: alert.Value, Value: level}},
			})
			if err != nil {
				t.Fatal(err)
			}
			return a
		}
		above := add(alert.GreaterThan, 99.05)
		crosses := make([]alert.Alert, 49)
		for i := range crosses {
			crosses[i] = add(alert.CrossesAbove, 99.01+0.02*float64(i))
		}
		events := func(a alert.Alert) []alert.Event {
			es, err := svc.Events(t.Context(), owner, a.ID, id.Nil, 100)
			if err != nil {
				t.Fatal(err)
			}
			return es
		}
		start := clk.Now()
		bar := func(n int) int64 { return start.Add(time.Duration(n) * time.Minute).UnixMilli() }
		time.Sleep(30 * time.Minute)
		synctest.Wait()

		// Events come newest first.
		es := events(above)
		if len(es) != missed+2 {
			t.Fatalf("closing above 99.05 fired %d times, want once on each of the %d bars after the first", len(es), missed+2)
		}
		for i, e := range es {
			n := missed + 2 - i
			if e.BarT != bar(n) || e.Late != (n <= missed) {
				t.Errorf("event %d of closing above: bar %v late %v, want bar %d (late %v), in bar order", i, time.UnixMilli(e.BarT).UTC(), e.Late, n, n <= missed)
			}
		}
		for i, a := range crosses {
			level := 99.01 + 0.02*float64(i)
			want := 1
			for price(want) <= level {
				want++
			}
			es := events(a)
			if len(es) != 1 || es[0].BarT != bar(want) || !es[0].Late {
				t.Errorf("crossing %v fired %+v, want once, late, on bar %d", level, es, want)
			}
		}

		due, err := store.Claim(t.Context(), clk.Now().UnixMilli(), clk.Now().UnixMilli(), 200)
		keys := map[string]bool{}
		for _, d := range due {
			keys[d.Key] = true
		}
		if want := missed + 2 + len(crosses); err != nil || len(due) != want || len(keys) != want {
			t.Errorf("outbox = %d rows with %d keys, %v; want one row and key per firing, %d", len(due), len(keys), err, want)
		}
	})
}
