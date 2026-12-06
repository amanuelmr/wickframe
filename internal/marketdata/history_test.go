// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

const (
	minute = int64(60_000)
	listT  = int64(1_767_225_600_000) // the source's first bar
)

var (
	aaa = marketdata.Instrument{ID: 1, Source: "src", Symbol: "AAA", Status: marketdata.StatusActive}
	// 1000 bars after the first one, 30 s into a forming bar.
	now = time.UnixMilli(listT + 1000*minute + 30_000)
	all = marketdata.Range{From: 0, To: math.MaxInt64}
)

// source is a 1m series from listT up to the forming bar, recording requests.
type source struct {
	mu       sync.Mutex
	requests []marketdata.Range
	fail     error
	block    chan struct{}
	quiet    []int64 // bars without trades, which the source leaves out
}

func (s *source) connector() *stubConnector {
	return &stubConnector{history: func(_ context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
		if s.block != nil {
			<-s.block
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requests = append(s.requests, marketdata.Range{From: req.From, To: req.To})
		if s.fail != nil {
			return nil, s.fail
		}
		var out []marketdata.Candle
		first := listT + max(0, (req.From-listT+minute-1)/minute)*minute // the first aligned open at or after From
		for t := first; t < req.To && t+minute <= now.UnixMilli(); t += minute {
			if slices.Contains(s.quiet, (t-listT)/minute) {
				continue
			}
			out = append(out, marketdata.Candle{TF: req.TF, T: t, O: 1, H: 1, L: 1, C: 1})
		}
		return out, nil
	}}
}

func newHistory(store *memStore, src *source) *marketdata.History {
	return marketdata.NewHistory(store, store, clock.NewFake(now), map[string]marketdata.Connector{"src": src.connector()})
}

func times(cs []marketdata.Candle) []int64 {
	out := make([]int64, len(cs))
	for i, c := range cs {
		out[i] = (c.T - listT) / minute
	}
	return out
}

func span(from, to int64) []int64 {
	var out []int64
	for i := from; i <= to; i++ {
		out = append(out, i)
	}
	return out
}

func TestHistoryFetchesWhatTheStoreLacksOnceAndUpToTheLastClosedBar(t *testing.T) {
	store, src := newMemStore(), &source{}
	h := newHistory(store, src)

	for range 2 {
		got, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10)
		if err != nil {
			t.Fatal(err)
		}
		// Bar 1000 is forming; 990 to 999 have closed.
		if diff := cmp.Diff(span(990, 999), times(got)); diff != "" {
			t.Errorf("bars (-want +got):\n%s", diff)
		}
	}
	end := listT + 1000*minute // the forming bar's open time
	if diff := cmp.Diff([]marketdata.Range{{From: end - 10*minute, To: end}}, src.requests); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}

	// A longer page fetches only the older part.
	got, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 15)
	if err != nil || len(got) != 15 {
		t.Fatalf("Candles = %d bars, %v", len(got), err)
	}
	if want := (marketdata.Range{From: end - 15*minute, To: end - 10*minute}); src.requests[1] != want || len(src.requests) != 2 {
		t.Errorf("requests = %+v, want a second one for %+v", src.requests, want)
	}
}

func TestHistoryRecordsAPeriodWithoutBarsAsCovered(t *testing.T) {
	store, src := newMemStore(), &source{}
	h := newHistory(store, src)
	before := marketdata.Range{From: listT - 100*minute, To: listT + 5*minute}
	for range 2 {
		got, err := h.Candles(t.Context(), aaa, marketdata.TF1m, before, 1000)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(span(0, 4), times(got)); diff != "" {
			t.Errorf("bars (-want +got):\n%s", diff)
		}
	}
	if len(src.requests) != 1 {
		t.Errorf("sent %d requests, want 1: the empty period before the first bar is covered", len(src.requests))
	}
}

func TestHistoryFetchesFurtherBackWhenASourceLeavesOutBars(t *testing.T) {
	store, src := newMemStore(), &source{quiet: []int64{995}}
	h := newHistory(store, src)
	got, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(slices.Concat(span(989, 994), span(996, 999)), times(got)); diff != "" {
		t.Errorf("bars (-want +got):\n%s", diff)
	}
	end := listT + 1000*minute
	if diff := cmp.Diff([]marketdata.Range{{From: end - 10*minute, To: end}, {From: end - 20*minute, To: end - 10*minute}}, src.requests); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}

	// A window with no bars ends the search, as before the first bar.
	src.requests = nil
	if got, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 2000); err != nil || len(got) != 999 {
		t.Fatalf("Candles = %d bars, %v; want the source's 999", len(got), err)
	}
	if diff := cmp.Diff([]marketdata.Range{{From: end - 2000*minute, To: end - 20*minute}, {From: end - 4000*minute, To: end - 2000*minute}}, src.requests); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

func TestHistoryAsksTheSourceOnceForConcurrentRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{block: make(chan struct{})}
		h := newHistory(store, src)
		var wg sync.WaitGroup
		results := make([][]marketdata.Candle, 3)
		for i := range results {
			wg.Go(func() {
				got, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10)
				if err != nil {
					t.Error(err)
				}
				results[i] = got
			})
		}
		synctest.Wait()
		close(src.block)
		wg.Wait()
		if len(src.requests) != 1 {
			t.Errorf("sent %d requests for three identical loads, want 1", len(src.requests))
		}
		for _, got := range results {
			if !slices.Equal(times(got), span(990, 999)) {
				t.Errorf("a waiting caller got bars %v", times(got))
			}
		}
	})
}

func TestHistoryReportsASourceFailureAndRetriesLater(t *testing.T) {
	store, src := newMemStore(), &source{fail: errors.New("HTTP 502")}
	h := newHistory(store, src)
	_, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10)
	var se *marketdata.SourceError
	if !errors.As(err, &se) || se.Source != "src" {
		t.Fatalf("Candles = %v, want a SourceError for src", err)
	}
	src.fail = nil
	if got, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10); err != nil || len(got) != 10 {
		t.Fatalf("Candles after the source recovers = %d bars, %v", len(got), err)
	}
	if len(src.requests) != 2 {
		t.Errorf("sent %d requests, want 2: a failed range is not covered", len(src.requests))
	}
}

func TestHistoryServesTheStoreForASourceWithoutAConnector(t *testing.T) {
	store := newMemStore()
	_ = store.UpsertCandles(t.Context(), []marketdata.Candle{{InstrumentID: 1, TF: marketdata.TF1m, T: listT, O: 1, H: 1, L: 1, C: 1}})
	h := marketdata.NewHistory(store, store, clock.NewFake(now), nil)
	got, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10)
	if err != nil || !slices.Equal(times(got), []int64{0}) {
		t.Errorf("Candles = %v, %v; want the stored bar", times(got), err)
	}
}

func TestHistoryAsksOnceForLoadsOfASeriesMomentsApart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{block: make(chan struct{})}
		// The bubble's clock, moved so the source's bars are in the past.
		h := marketdata.NewHistory(store, store, offsetClock(time.Until(now)), map[string]marketdata.Connector{"src": src.connector()})
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				if _, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 10); err != nil {
					t.Error(err)
				}
			})
			time.Sleep(3 * time.Millisecond)
		}
		synctest.Wait()
		close(src.block)
		wg.Wait()
		if len(src.requests) != 1 {
			t.Errorf("sent %d requests for two loads 3 ms apart, want 1", len(src.requests))
		}
	})
}

type offsetClock time.Duration

func (o offsetClock) Now() time.Time { return time.Now().Add(time.Duration(o)) }

func TestHistoryFetchesABarAsSoonAsItsCalendarPeriodEnds(t *testing.T) {
	day := func(y int, m time.Month, d int) int64 { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).UnixMilli() }
	at := time.Date(2026, 3, 2, 0, 0, 30, 0, time.UTC) // a Monday, 30 s in
	for _, tt := range []struct {
		tf   marketdata.Timeframe
		want marketdata.Range // three bars, ending at the forming bar's open
	}{
		{marketdata.TF1D, marketdata.Range{From: day(2026, 2, 27), To: day(2026, 3, 2)}},
		{marketdata.TF1W, marketdata.Range{From: day(2026, 2, 9), To: day(2026, 3, 2)}},
		{marketdata.TF1M, marketdata.Range{From: day(2025, 12, 1), To: day(2026, 3, 1)}},
	} {
		var got []marketdata.Range
		c := &stubConnector{history: func(_ context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
			got = append(got, marketdata.Range{From: req.From, To: req.To})
			return nil, nil
		}}
		store := newMemStore()
		h := marketdata.NewHistory(store, store, clock.NewFake(at), map[string]marketdata.Connector{"src": c})
		if _, err := h.Candles(t.Context(), aaa, tt.tf, all, 3); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]marketdata.Range{tt.want}, got); diff != "" {
			t.Errorf("%v requests (-want +got):\n%s", tt.tf, diff)
		}
	}
}

func TestHistoryLoadThatWaitedStillFetchesWhatItsWindowLacks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{block: make(chan struct{})}
		h := newHistory(store, src)
		var wg sync.WaitGroup
		got := make([]int, 2)
		for i, limit := range []int{10, 20} {
			wg.Go(func() {
				cs, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, limit)
				if err != nil {
					t.Error(err)
				}
				got[i] = len(cs)
			})
			synctest.Wait()
		}
		close(src.block)
		wg.Wait()
		if !slices.Equal(got, []int{10, 20}) || len(src.requests) != 2 {
			t.Errorf("got %v bars with %d requests, want [10 20] with 2: the second asks only for the older part", got, len(src.requests))
		}
	})
}

func TestHistoryFetchesAHoleBetweenCoveredAndLiveBars(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{}
		h := newHistory(store, src)
		// An earlier load covers bars 971 to 980.
		if _, err := h.Candles(t.Context(), aaa, marketdata.TF1m, marketdata.Range{From: 0, To: listT + 981*minute}, 10); err != nil {
			t.Fatal(err)
		}
		// The stream then stores 990 to 999 through the persister, after
		// missing 981 to 989.
		hub := bus.New[marketdata.CandleUpdate]()
		p := marketdata.NewPersister(store, hub)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- p.Run(ctx) }()
		for i := int64(990); i < 1000; i++ {
			hub.Publish(marketdata.ClosedTopic, marketdata.CandleUpdate{
				InstrumentID: aaa.ID, Sub: marketdata.StreamSub{Symbol: "AAA", TF: marketdata.TF1m},
				T: listT + i*minute, O: 1, H: 1, L: 1, C: 1, Closed: true,
			})
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		cov, err := store.Coverage(t.Context(), marketdata.Series{InstrumentID: aaa.ID, TF: marketdata.TF1m}, all)
		if err != nil {
			t.Fatal(err)
		}
		if want := []marketdata.Range{{From: listT + 971*minute, To: listT + 981*minute}}; !cmp.Equal(want, cov) {
			t.Errorf("coverage after storing live bars = %+v, want only the loaded %+v", cov, want)
		}

		got, err := h.Candles(t.Context(), aaa, marketdata.TF1m, all, 30)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(span(970, 999), times(got)); diff != "" {
			t.Errorf("bars (-want +got):\n%s", diff)
		}
		if want := (marketdata.Range{From: listT + 981*minute, To: listT + 1000*minute}); !slices.Contains(src.requests, want) {
			t.Errorf("requests = %+v, want one for the hole and the live bars, %+v", src.requests, want)
		}
	})
}

func TestHistoryAsksForNothingOlderThanTheSourcesDepth(t *testing.T) {
	for _, tt := range []struct {
		tf   marketdata.Timeframe
		want marketdata.Range
	}{
		// The source keeps 10 bars, the forming 1000 and 991 to 999.
		{marketdata.TF1m, marketdata.Range{From: listT + 991*minute, To: listT + 1000*minute}},
		// The 3m bar opening at 990 lacks a minute, so the oldest whole one opens at 993.
		{marketdata.TF3m, marketdata.Range{From: listT + 993*minute, To: listT + 999*minute}},
	} {
		store, src := newMemStore(), &source{}
		c := src.connector()
		c.depth, c.native = 10, []marketdata.Timeframe{marketdata.TF1m}
		h := marketdata.NewHistory(store, store, clock.NewFake(now), map[string]marketdata.Connector{"src": marketdata.Derive(c, clock.NewFake(now))})
		if _, err := h.Candles(t.Context(), aaa, tt.tf, all, 100); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]marketdata.Range{tt.want}, src.requests); diff != "" {
			t.Errorf("%v requests (-want +got):\n%s", tt.tf, diff)
		}
		if cov, _ := store.Coverage(t.Context(), marketdata.Series{InstrumentID: aaa.ID, TF: tt.tf}, all); len(cov) != 1 || cov[0].From != tt.want.From {
			t.Errorf("%v coverage = %+v, want none before %d", tt.tf, cov, tt.want.From)
		}
	}
}
