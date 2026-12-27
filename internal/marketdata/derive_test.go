// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

// deriveStub serves History from bars, keyed by timeframe, and runs Stream by
// handing its sink to script.
type deriveStub struct {
	native, stream []marketdata.Timeframe
	depth          int
	bars           map[marketdata.Timeframe][]marketdata.Candle
	script         func(subs []marketdata.StreamSub, sink marketdata.StreamSink)

	mu       sync.Mutex
	requests []marketdata.HistoryRequest
}

func (s *deriveStub) Info() marketdata.ConnectorInfo {
	return marketdata.ConnectorInfo{ID: "stub", NativeTimeframes: s.native, StreamTimeframes: s.stream, Limits: marketdata.Limits{HistoryDepth: s.depth}}
}

func (s *deriveStub) Instruments(context.Context) ([]marketdata.Instrument, error) { return nil, nil }

func (s *deriveStub) History(_ context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	var out []marketdata.Candle
	for _, c := range s.bars[req.TF] {
		if c.T >= req.From && c.T < req.To {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *deriveStub) Stream(ctx context.Context, subs []marketdata.StreamSub, _ <-chan []marketdata.StreamSub, sink marketdata.StreamSink) error {
	s.script(subs, sink)
	<-ctx.Done()
	return fmt.Errorf("stub stream: %w", ctx.Err())
}

const t0 = int64(1_767_225_600_000) // 2026-01-01T00:00:00Z, a Thursday

func TestDerive_FRDATA07_BuildsATimeframeFromTheCoarsestNativeOneNestingInIt(t *testing.T) {
	native := []marketdata.Timeframe{marketdata.TF1m, marketdata.TF5m, marketdata.TF1h, marketdata.TF4h, marketdata.TF1D}
	for tf, want := range map[marketdata.Timeframe]marketdata.Timeframe{
		marketdata.TF3m: marketdata.TF1m, marketdata.TF15m: marketdata.TF5m, marketdata.TF2h: marketdata.TF1h,
		marketdata.TF6h: marketdata.TF1h, marketdata.TF12h: marketdata.TF4h, marketdata.TF1W: marketdata.TF1D,
		marketdata.TF1M: marketdata.TF1D, marketdata.TF4h: marketdata.TF4h,
	} {
		src := &deriveStub{native: native}
		later := clock.NewFake(time.UnixMilli(t0).AddDate(1, 0, 0))
		if _, err := marketdata.Derive(src, later).History(t.Context(), marketdata.HistoryRequest{Symbol: "X", TF: tf, From: t0, To: t0 + 1}); err != nil {
			t.Fatal(err)
		}
		if len(src.requests) != 1 || src.requests[0].TF != want {
			t.Errorf("%v is fetched as %+v, want one request for %v", tf, src.requests, want)
		}
	}
}

func part(i int64, o, h, l, c, v float64) marketdata.Candle {
	return marketdata.Candle{TF: marketdata.TF1m, T: t0 + i*minute, O: o, H: h, L: l, C: c, V: v}
}

func TestDerive_FRDATA07_HistoryFoldsBarsIntoBucketsOpeningAtTheirStart(t *testing.T) {
	src := &deriveStub{native: []marketdata.Timeframe{marketdata.TF1m}, bars: map[marketdata.Timeframe][]marketdata.Candle{
		marketdata.TF1m: {
			part(1, 10, 12, 9, 11, 1), part(2, 11, 15, 11, 14, 2), // no trades in minute 0
			part(3, 14, 14, 8, 9, 0.5), part(5, 9, 10, 9, 10, 0.25),
			part(6, 10, 11, 10, 11, 1), // bucket 6 is forming
		},
	}}
	// 7½ minutes in, the bar of minutes 6 to 8 is forming.
	d := marketdata.Derive(src, clock.NewFake(time.UnixMilli(t0+7*minute+30_000)))
	got, err := d.History(t.Context(), marketdata.HistoryRequest{Symbol: "X", TF: marketdata.TF3m, From: t0, To: t0 + 9*minute})
	if err != nil {
		t.Fatal(err)
	}
	want := []marketdata.Candle{
		{TF: marketdata.TF3m, T: t0, O: 10, H: 15, L: 9, C: 14, V: 3, Derived: true},
		{TF: marketdata.TF3m, T: t0 + 3*minute, O: 14, H: 14, L: 8, C: 10, V: 0.75, Derived: true},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("bars (-want +got):\n%s", diff)
	}
	if want := []marketdata.HistoryRequest{{Symbol: "X", TF: marketdata.TF1m, From: t0, To: t0 + 6*minute}}; !cmp.Equal(want, src.requests) {
		t.Errorf("requests = %+v, want %+v", src.requests, want)
	}
}

func TestDerive_FRDATA07_HistoryLeavesOutBucketsOlderThanTheSourceKeeps(t *testing.T) {
	src := &deriveStub{native: []marketdata.Timeframe{marketdata.TF1m}, depth: 5, bars: map[marketdata.Timeframe][]marketdata.Candle{
		marketdata.TF1m: {part(1, 1, 1, 1, 1, 1), part(2, 1, 1, 1, 1, 1), part(3, 1, 1, 1, 1, 1)},
	}}
	// The source keeps minutes 3 to 7, so the bucket of minutes 0 to 2 would lack its first.
	d := marketdata.Derive(src, clock.NewFake(time.UnixMilli(t0+7*minute+30_000)))
	got, err := d.History(t.Context(), marketdata.HistoryRequest{Symbol: "X", TF: marketdata.TF3m, From: t0, To: t0 + 6*minute})
	if err != nil || len(got) != 1 || got[0].T != t0+3*minute {
		t.Errorf("History = %+v, %v; want only the bar opening at minute 3", got, err)
	}
}

func TestDerive_FRDATA07_StreamFoldsTheBaseSeriesAfterLoadingTheBarsSoFar(t *testing.T) {
	x1m := marketdata.StreamSub{Symbol: "X", TF: marketdata.TF1m}
	x3m := marketdata.StreamSub{Symbol: "X", TF: marketdata.TF3m}
	update := func(i int64, c float64, closed bool) marketdata.CandleUpdate {
		return marketdata.CandleUpdate{Sub: x1m, T: t0 + i*minute, O: c, H: c, L: c, C: c, V: 1, Closed: closed}
	}
	var inner []marketdata.StreamSub
	done := make(chan struct{})
	src := &deriveStub{
		native: []marketdata.Timeframe{marketdata.TF1m}, stream: []marketdata.Timeframe{marketdata.TF1m},
		bars: map[marketdata.Timeframe][]marketdata.Candle{marketdata.TF1m: {part(0, 5, 6, 4, 5, 2)}},
		script: func(subs []marketdata.StreamSub, sink marketdata.StreamSink) {
			inner = subs
			for _, u := range []marketdata.CandleUpdate{
				update(1, 7, false), update(1, 8, true), // the stream starts in the first bucket's second bar
				update(2, 3, false), update(2, 3, true), // its last bar closes it
				update(4, 9, true),  // no trades in minute 3, and none in 5
				update(6, 1, false), // a newer bucket closes the one before
			} {
				sink.Candle(u)
			}
			close(done)
		},
	}
	var got []marketdata.CandleUpdate
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-done
		cancel()
	}()
	_ = marketdata.Derive(src, clock.NewFake(time.UnixMilli(t0))).Stream(ctx, []marketdata.StreamSub{x3m, x1m}, nil, sinkFunc(func(u marketdata.CandleUpdate) {
		if u.Sub == x3m {
			got = append(got, u)
		}
	}))

	bar := func(i int64, o, h, l, c, v float64, closed bool) marketdata.CandleUpdate {
		return marketdata.CandleUpdate{Sub: x3m, T: t0 + i*minute, O: o, H: h, L: l, C: c, V: v, Closed: closed}
	}
	want := []marketdata.CandleUpdate{
		bar(0, 5, 7, 4, 7, 3, false), bar(0, 5, 8, 4, 8, 3, false),
		bar(0, 5, 8, 3, 3, 4, false), bar(0, 5, 8, 3, 3, 4, true),
		bar(3, 9, 9, 9, 9, 1, false),
		bar(3, 9, 9, 9, 9, 1, true), bar(6, 1, 1, 1, 1, 1, false),
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("3m updates (-want +got):\n%s", diff)
	}
	if want := []marketdata.StreamSub{x1m}; !cmp.Equal(want, inner) {
		t.Errorf("streamed %+v, want %+v once", inner, want)
	}
	if want := []marketdata.HistoryRequest{{Symbol: "X", TF: marketdata.TF1m, From: t0, To: t0 + minute}}; !cmp.Equal(want, src.requests) {
		t.Errorf("requests = %+v, want %+v", src.requests, want)
	}
}

func TestDerive_FRDATA07_StreamLoadsTheBarsSoFarCoarsestFirst(t *testing.T) {
	x1M := marketdata.StreamSub{Symbol: "X", TF: marketdata.TF1M}
	first := t0 + (2*24+9)*60*minute + 5*minute // 2 days, 9 hours and 5 minutes into the month
	done := make(chan struct{})
	src := &deriveStub{
		// 4h bars do not nest in 6h ones, so they cannot follow them.
		native: []marketdata.Timeframe{marketdata.TF1m, marketdata.TF1h, marketdata.TF4h, marketdata.TF6h, marketdata.TF1D},
		stream: []marketdata.Timeframe{marketdata.TF1m},
		script: func(_ []marketdata.StreamSub, sink marketdata.StreamSink) {
			sink.Candle(marketdata.CandleUpdate{Sub: marketdata.StreamSub{Symbol: "X", TF: marketdata.TF1m}, T: first, O: 1, H: 1, L: 1, C: 1})
			close(done)
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-done
		cancel()
	}()
	_ = marketdata.Derive(src, clock.NewFake(time.UnixMilli(first))).Stream(ctx, []marketdata.StreamSub{x1M}, nil, sinkFunc(func(marketdata.CandleUpdate) {}))
	day, hour := 24*60*minute, 60*minute
	want := []marketdata.HistoryRequest{
		{Symbol: "X", TF: marketdata.TF1D, From: t0, To: t0 + 2*day},
		{Symbol: "X", TF: marketdata.TF6h, From: t0 + 2*day, To: t0 + 2*day + 6*hour},
		{Symbol: "X", TF: marketdata.TF1h, From: t0 + 2*day + 6*hour, To: t0 + 2*day + 9*hour},
		{Symbol: "X", TF: marketdata.TF1m, From: t0 + 2*day + 9*hour, To: first},
	}
	if diff := cmp.Diff(want, src.requests); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

// sessionStub is a deriveStub whose instruments trade in US equity hours.
type sessionStub struct{ deriveStub }

func (*sessionStub) Session() string { return "us_equities" }

func TestDerive_FRDATA07_HoursInASessionMarketCountFromItsOpen(t *testing.T) {
	open := time.Date(2026, 12, 23, 14, 30, 0, 0, time.UTC).UnixMilli() // 9:30 in New York
	const half = 30 * minute
	bars := make([]marketdata.Candle, 0, 13)
	for i := range int64(13) { // 9:30 to the 16:00 close
		p := float64(i + 1)
		bars = append(bars, marketdata.Candle{TF: marketdata.TF30m, T: open + i*half, O: p, H: p, L: p, C: p, V: 1})
	}
	x30 := marketdata.StreamSub{Symbol: "X", TF: marketdata.TF30m}
	x1h := marketdata.StreamSub{Symbol: "X", TF: marketdata.TF1h}
	done := make(chan struct{})
	src := &sessionStub{deriveStub{
		native: []marketdata.Timeframe{marketdata.TF30m}, stream: []marketdata.Timeframe{marketdata.TF30m},
		bars: map[marketdata.Timeframe][]marketdata.Candle{marketdata.TF30m: bars},
		script: func(_ []marketdata.StreamSub, sink marketdata.StreamSink) {
			sink.Candle(marketdata.CandleUpdate{Sub: x30, T: open + 12*half, O: 13, H: 13, L: 13, C: 13, V: 1, Closed: true})
			close(done)
		},
	}}
	clk := clock.NewFake(time.UnixMilli(open + 13*half + minute))
	d := marketdata.Derive(src, clk)

	for tf, want := range map[marketdata.Timeframe][]int64{
		marketdata.TF1h: {0, 2, 4, 6, 8, 10, 12},
		marketdata.TF4h: {0, 8},
	} {
		got, err := d.History(t.Context(), marketdata.HistoryRequest{Symbol: "X", TF: tf, From: open - 24*60*minute, To: open + 24*60*minute})
		if err != nil {
			t.Fatal(err)
		}
		opens := make([]int64, 0, len(got))
		for _, c := range got {
			opens = append(opens, (c.T-open)/half)
		}
		if !cmp.Equal(want, opens) {
			t.Errorf("%v bars open at %v half hours after 9:30, want %v", tf, opens, want)
		}
	}

	var got []marketdata.CandleUpdate
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-done
		cancel()
	}()
	_ = d.Stream(ctx, []marketdata.StreamSub{x1h}, nil, sinkFunc(func(u marketdata.CandleUpdate) { got = append(got, u) }))
	// The 15:30 bar closes with the session at 16:00, not at 16:30.
	want := []marketdata.CandleUpdate{{Sub: x1h, T: open + 12*half, O: 13, H: 13, L: 13, C: 13, V: 1, Closed: true}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("1h updates (-want +got):\n%s", diff)
	}
}
