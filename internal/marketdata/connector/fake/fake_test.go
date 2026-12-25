// SPDX-License-Identifier: AGPL-3.0-only

package fake

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

type event struct {
	At time.Duration
	U  marketdata.CandleUpdate
}

type recorder struct {
	start  time.Time
	events []event
}

func (r *recorder) Candle(u marketdata.CandleUpdate) {
	r.events = append(r.events, event{time.Since(r.start), u})
}

var btc = marketdata.StreamSub{Symbol: "BTCUSD", TF: marketdata.TF1m}

func TestScenarioPlaysExactlyForASeed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sec := time.Second
		f := New(Scenario{Seed: 7, Price: 100, Steps: []Step{
			{Kind: Tick, Wait: sec},
			{Kind: Tick, Wait: sec},
			{Kind: Close, Wait: sec},
			{Kind: Tick, Wait: sec},
			{Kind: Disconnect, Wait: 0},
			{Kind: Tick, Wait: 5 * sec},
			{Kind: Close, Wait: sec},
			{Kind: Correct, Wait: sec},
		}}, clock.NewFake(time.Date(2026, 1, 1, 0, 0, 30, 0, time.UTC)))
		r := &recorder{start: time.Now()}
		subs := []marketdata.StreamSub{btc}

		if err := f.Stream(t.Context(), subs, nil, r); !errors.Is(err, ErrDisconnected) {
			t.Fatalf("first Stream = %v, want ErrDisconnected", err)
		}
		if err := f.Stream(t.Context(), subs, nil, r); err != nil {
			t.Fatalf("second Stream = %v, want nil at the end of the scenario", err)
		}

		t0 := int64(1_767_225_600_000) // 2026-01-01T00:00:00Z, the bar holding the clock's time
		t1 := t0 + 60_000
		u := func(t int64, o, h, l, c, v float64, closed bool, rev int16) marketdata.CandleUpdate {
			return marketdata.CandleUpdate{Sub: btc, T: t, O: o, H: h, L: l, C: c, V: v, Closed: closed, Rev: rev}
		}
		want := []event{
			{1 * sec, u(t0, 100, 100, 99.99, 99.99, 0.861, false, 0)},
			{2 * sec, u(t0, 100, 100, 99.89, 99.89, 1.8082, false, 0)},
			{3 * sec, u(t0, 100, 100, 99.89, 99.89, 1.8082, true, 0)},
			{4 * sec, u(t1, 99.89, 100, 99.89, 100, 0.134, false, 0)},
			{9 * sec, u(t1, 99.89, 100.15, 99.89, 100.15, 0.3202, false, 0)},
			{10 * sec, u(t1, 99.89, 100.15, 99.89, 100.15, 0.3202, true, 0)},
			{11 * sec, u(t1, 99.89, 100.21, 99.89, 100.21, 0.3202, true, 1)},
		}
		if diff := cmp.Diff(want, r.events); diff != "" {
			t.Errorf("updates (-want +got):\n%s", diff)
		}
	})
}

func TestAMissedBarIsInHistoryButNeverSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := New(Scenario{Price: 100, Steps: []Step{
			{Kind: Close, Price: 99},
			{Kind: Miss, Price: 101},
			{Kind: Tick, Price: 102},
			{Kind: Close},
		}}, clock.NewFake(time.UnixMilli(0)))
		r := &recorder{start: time.Now()}
		if err := f.Stream(t.Context(), []marketdata.StreamSub{btc}, nil, r); err != nil {
			t.Fatal(err)
		}
		var sent []float64
		for _, e := range r.events {
			if e.U.Closed {
				sent = append(sent, float64(e.U.T), e.U.C)
			}
		}
		if want := []float64{0, 99, 120_000, 102}; !cmp.Equal(sent, want) {
			t.Errorf("closed bars sent (t, close) = %v, want %v: the bar at 60000 missed", sent, want)
		}
		h, err := f.History(t.Context(), marketdata.HistoryRequest{Symbol: btc.Symbol, TF: btc.TF, From: 0, To: 1 << 62})
		if err != nil || len(h) != 3 || h[1].T != 60_000 || h[1].C != 101 || h[1].H != 101 || h[1].L != 99 {
			t.Errorf("History = %+v, %v, want the missed bar at 60000 closing at 101", h, err)
		}
	})
}

func TestDemoRunsUntilCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute+time.Second/2)
		defer cancel()
		r := &recorder{start: time.Now()}

		err := New(Demo(), clock.System{}).Stream(ctx, []marketdata.StreamSub{btc}, nil, r)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Stream = %v, want context.DeadlineExceeded", err)
		}

		if len(r.events) != 180 {
			t.Fatalf("got %d updates, want 180 in 3 minutes", len(r.events))
		}
		var closes []int64
		for _, e := range r.events {
			if u := e.U; u.L > min(u.O, u.C) || u.H < max(u.O, u.C) || u.V < 0 {
				t.Fatalf("update at %v breaks the candle invariants: %+v", e.At, u)
			}
			if e.U.Closed {
				closes = append(closes, e.U.T)
			}
		}
		want := []int64{946_684_800_000, 946_684_860_000, 946_684_920_000}
		if diff := cmp.Diff(want, closes); diff != "" {
			t.Errorf("closed bar times (-want +got):\n%s", diff)
		}
	})
}

func TestTheInstrumentsSettingListsThatManyInstruments(t *testing.T) {
	for _, tc := range []struct {
		setting string
		want    []string // the first and last symbols
		err     bool
	}{
		{"", []string{"DEMO", "DEMO"}, false},
		{"1", []string{"DEMO", "DEMO"}, false},
		{"500", []string{"DEMO", "DEMO500"}, false},
		{"0", nil, true},
		{"1001", nil, true},
		{"many", nil, true},
	} {
		sc, err := WithSettings(Demo(), map[string]string{"instruments": tc.setting})
		if (err != nil) != tc.err {
			t.Errorf("instruments %q: err = %v, want an error %v", tc.setting, err, tc.err)
		}
		if tc.err {
			continue
		}
		ins, err := New(sc, clock.System{}).Instruments(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got := []string{ins[0].Symbol, ins[len(ins)-1].Symbol}; !slices.Equal(got, tc.want) {
			t.Errorf("instruments %q: first and last %q, want %q", tc.setting, got, tc.want)
		}
		if tc.setting == "500" && (len(ins) != 500 || ins[1].Symbol != "DEMO002" || ins[1].Display != "DEMO002/USD") {
			t.Errorf("instruments 500: %d, second %+v", len(ins), ins[1])
		}
	}
}
