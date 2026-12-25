// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/session"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

var series1m = marketdata.Series{InstrumentID: aaa.ID, TF: marketdata.TF1m}

// bar returns aaa's 1m bar i bars after listT, as the source has it.
func bar(i int64) marketdata.Candle {
	return marketdata.Candle{InstrumentID: aaa.ID, TF: marketdata.TF1m, T: listT + i*minute, O: 1, H: 1, L: 1, C: 1}
}

// gapsRig runs Gaps over a store holding aaa, with src as aaa's source unless
// it is nil, and reads what Gaps publishes.
type gapsRig struct {
	store   *memStore
	history *marketdata.History
	g       *marketdata.Gaps
	closed  *bus.Sub[marketdata.CandleUpdate]
	notices *bus.Sub[marketdata.Gap]
}

func runGaps(t *testing.T, store *memStore, src *stubConnector) *gapsRig {
	t.Helper()
	if err := store.UpsertInstruments(t.Context(), []marketdata.Instrument{aaa}); err != nil {
		t.Fatal(err)
	}
	connectors := marketdata.ConnectorMap{}
	if src != nil {
		connectors["src"] = src
	}
	clk := clock.NewFake(now)
	hub, notices := bus.New[marketdata.CandleUpdate](), bus.New[marketdata.Gap]()
	r := &gapsRig{
		store: store, closed: hub.SubscribeLossless(marketdata.ClosedTopic),
		notices: notices.SubscribeLossless(marketdata.CandleTopic(aaa.ID, marketdata.TF1m)),
	}
	r.history = marketdata.NewHistory(store, store, clk, connectors)
	r.g = marketdata.NewGaps(store, r.history, hub, notices, clk, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = r.g.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return r
}

func storeBars(t *testing.T, store *memStore, cs ...marketdata.Candle) {
	t.Helper()
	if err := store.UpsertCandles(t.Context(), cs); err != nil {
		t.Fatal(err)
	}
}

// recorded returns every gap Gaps has recorded, in any status.
func recorded(store *memStore) []marketdata.Gap {
	synctest.Wait()
	store.mu.Lock()
	defer store.mu.Unlock()
	return append([]marketdata.Gap(nil), store.gaps...)
}

func ranges(gaps []marketdata.Gap) []marketdata.Range {
	out := make([]marketdata.Range, 0, len(gaps))
	for _, g := range gaps {
		out = append(out, g.Range)
	}
	return out
}

func TestGapsInASessionMarketLeaveOutTheTimeItIsClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		at := func(s string) marketdata.Candle {
			v, _ := time.Parse(time.RFC3339, s)
			return marketdata.Candle{InstrumentID: aaa.ID, TF: marketdata.TF1m, T: v.UnixMilli(), O: 1, H: 1, L: 1, C: 1}
		}
		store := newMemStore()
		// Friday's last regular minute, then Monday after Christmas.
		storeBars(t, store, at("2026-12-24T17:59:00Z"))
		r := runGaps(t, store, nil)
		r.g.Resumed(series1m, session.USEquities, 0, at("2026-12-28T14:30:00Z").T)
		if gaps := recorded(store); len(gaps) != 0 {
			t.Fatalf("gaps %v over the holiday and the weekend, want none", ranges(gaps))
		}
		r.g.Resumed(series1m, session.USEquities, 0, at("2026-12-28T14:35:00Z").T)
		want := []marketdata.Range{{From: at("2026-12-28T14:30:00Z").T, To: at("2026-12-28T14:35:00Z").T}}
		if diff := cmp.Diff(want, ranges(recorded(store))); diff != "" {
			t.Fatalf("gaps (-want +got):\n%s", diff)
		}
	})
}

func TestGapsRecordExactlyTheBarsMissedBeforeTheFirstResumedBar(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newMemStore()
		// The resumed bar 17 may already be stored when Gaps looks.
		storeBars(t, store, bar(10), bar(11), bar(12), bar(17))
		r := runGaps(t, store, nil)
		r.g.Resumed(series1m, "24x7", 0, bar(17).T)
		gaps := recorded(store)
		if diff := cmp.Diff([]marketdata.Range{{From: bar(13).T, To: bar(17).T}}, ranges(gaps)); diff != "" {
			t.Fatalf("gaps (-want +got):\n%s", diff)
		}
		if g := gaps[0]; g.Series != series1m || g.Reason != marketdata.GapDisconnect || g.Status != marketdata.GapPending {
			t.Errorf("gap %+v, want a pending disconnect gap of %+v", g, series1m)
		}
	})
}

func TestGapsRecordNoGapWhenNothingIsMissingOrNothingWasStored(t *testing.T) {
	for _, tt := range []struct {
		name    string
		stored  []int64
		resumed int64
	}{
		{"the next bar", []int64{10, 11}, 12},
		{"a bar already stored", []int64{10, 11, 12}, 11},
		{"a series never stored", nil, 12},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store := newMemStore()
				for _, i := range tt.stored {
					storeBars(t, store, bar(i))
				}
				runGaps(t, store, nil).g.Resumed(series1m, "24x7", 0, bar(tt.resumed).T)
				if got := recorded(store); len(got) > 0 {
					t.Errorf("gaps %+v, want none", got)
				}
			})
		})
	}
}

// expectClosed checks the bars published on ClosedTopic since the last call.
func expectClosed(t *testing.T, r *gapsRig, want ...int64) {
	t.Helper()
	synctest.Wait()
	var got []int64
	for {
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		u, err := r.closed.Next(ctx)
		cancel()
		if err != nil {
			break
		}
		if !u.Closed || u.InstrumentID != aaa.ID || u.Sub != (marketdata.StreamSub{Symbol: "AAA", TF: marketdata.TF1m}) {
			t.Errorf("published %+v, want a closed bar of AAA 1m", u)
		}
		got = append(got, (u.T-listT)/minute)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("published bars (-want +got):\n%s", diff)
	}
}

func expectNotice(t *testing.T, r *gapsRig, want marketdata.Range, status marketdata.GapStatus) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	g, err := r.notices.Next(ctx)
	if err != nil || g.Range != want || g.Status != status {
		t.Errorf("notice = %+v, %v; want %+v %s", g, err, want, status)
	}
}

func TestGapsBackfillAGapPublishTheBarsInOrderAndCoverIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{}
		storeBars(t, store, bar(10), bar(11))
		r := runGaps(t, store, src.connector())
		r.g.Resumed(series1m, "24x7", 0, bar(15).T)
		gap := marketdata.Range{From: bar(12).T, To: bar(15).T}
		expectClosed(t, r, 12, 13, 14)
		expectNotice(t, r, gap, marketdata.GapBackfilled)
		if gaps := recorded(store); len(gaps) != 1 || gaps[0].Status != marketdata.GapBackfilled {
			t.Errorf("gaps = %+v, want one backfilled", gaps)
		}
		got, _ := store.Candles(t.Context(), marketdata.CandleRange{InstrumentID: aaa.ID, TF: marketdata.TF1m, To: bar(15).T, Limit: 100})
		if diff := cmp.Diff(span(10, 14), times(got)); diff != "" {
			t.Errorf("stored bars (-want +got):\n%s", diff)
		}
		if cov, _ := store.Coverage(t.Context(), series1m, all); !cmp.Equal([]marketdata.Range{gap}, cov) {
			t.Errorf("coverage = %+v, want the gap %+v", cov, gap)
		}
	})
}

func TestGapsBackfillAGapTheSourceHasNoBarsForAsCoveredAndEmpty(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newMemStore()
		src := &stubConnector{history: func(context.Context, marketdata.HistoryRequest) ([]marketdata.Candle, error) {
			return nil, nil // a trading halt
		}}
		storeBars(t, store, bar(10))
		r := runGaps(t, store, src)
		r.g.Resumed(series1m, "24x7", 0, bar(15).T)
		gap := marketdata.Range{From: bar(11).T, To: bar(15).T}
		expectClosed(t, r)
		expectNotice(t, r, gap, marketdata.GapBackfilled)
		if cov, _ := store.Coverage(t.Context(), series1m, all); !cmp.Equal([]marketdata.Range{gap}, cov) {
			t.Errorf("coverage = %+v, want the gap %+v", cov, gap)
		}
	})
}

func TestGapsMarkAGapBeyondTheSourcesHistoryDepthUnrecoverable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{}
		c := src.connector()
		c.depth = 995 // the source keeps bars 6 to 1000, the forming one
		storeBars(t, store, bar(1))
		r := runGaps(t, store, c)
		r.g.Resumed(series1m, "24x7", 0, bar(9).T)
		expectClosed(t, r, 6, 7, 8)
		expectNotice(t, r, marketdata.Range{From: bar(2).T, To: bar(9).T}, marketdata.GapUnrecoverable)
		if diff := cmp.Diff([]marketdata.Range{{From: bar(6).T, To: bar(9).T}}, src.requests); diff != "" {
			t.Errorf("requests (-want +got):\n%s", diff)
		}
	})
}

func TestGapsRetryAFailingSourceWithBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{fail: errors.New("HTTP 502")}
		storeBars(t, store, bar(10))
		r := runGaps(t, store, src.connector())
		r.g.Resumed(series1m, "24x7", 0, bar(13).T)
		synctest.Wait()
		src.mu.Lock()
		src.fail = nil
		src.mu.Unlock()
		time.Sleep(time.Second) // the first backoff is at most 1 s
		expectClosed(t, r, 11, 12)
		if n := len(src.requests); n != 2 {
			t.Errorf("sent %d requests, want a failed one and its retry", n)
		}
	})
}

func TestGapsBackfillGapsStillPendingWhenTheyStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{}
		for _, r := range []marketdata.Range{{From: bar(20).T, To: bar(22).T}, {From: bar(5).T, To: bar(7).T}} {
			if err := store.AddGap(t.Context(), marketdata.Gap{
				ID: id.New(now), Series: series1m, Range: r, Reason: marketdata.GapDisconnect, Status: marketdata.GapPending,
			}); err != nil {
				t.Fatal(err)
			}
		}
		r := runGaps(t, store, src.connector())
		expectClosed(t, r, 5, 6, 20, 21)
	})
}

func TestGapsKeepABarWithAHigherRevAndBarsAfterTheGap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{}
		// Gap 11 to 13 is pending when a correction of 12 arrives live.
		if err := store.AddGap(t.Context(), marketdata.Gap{
			ID: id.New(now), Series: series1m, Range: marketdata.Range{From: bar(11).T, To: bar(14).T},
			Reason: marketdata.GapDisconnect, Status: marketdata.GapPending,
		}); err != nil {
			t.Fatal(err)
		}
		corrected := bar(12)
		corrected.C, corrected.Rev = 2, 1
		live := bar(14)
		live.C = 3 // differs from the source's bar 14
		storeBars(t, store, bar(10), corrected, live)
		r := runGaps(t, store, src.connector())
		expectClosed(t, r, 11, 12, 13)
		got, _ := store.Candles(t.Context(), marketdata.CandleRange{InstrumentID: aaa.ID, TF: marketdata.TF1m, To: bar(15).T, Limit: 100})
		if want := []marketdata.Candle{bar(10), bar(11), corrected, bar(13), live}; !cmp.Equal(want, got) {
			t.Errorf("stored bars %s", cmp.Diff(want, got))
		}
	})
}

func TestGapsWaitForAChartLoadOfTheSameSeriesInsteadOfAskingTwice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{block: make(chan struct{})}
		storeBars(t, store, bar(990))
		r := runGaps(t, store, src.connector())
		loaded := make(chan error, 1)
		go func() {
			_, err := r.history.Candles(t.Context(), aaa, marketdata.TF1m, all, 10) // fetches 990 to 999
			loaded <- err
		}()
		synctest.Wait()
		r.g.Resumed(series1m, "24x7", 0, bar(995).T)
		synctest.Wait()
		close(src.block)
		if err := <-loaded; err != nil {
			t.Fatal(err)
		}
		expectClosed(t, r, 991, 992, 993, 994)
		if diff := cmp.Diff([]marketdata.Range{{From: bar(990).T, To: bar(1000).T}}, src.requests); diff != "" {
			t.Errorf("requests (-want +got):\n%s", diff)
		}
	})
}

// failingBefore returns src's connector, failing every request that starts
// before bar(n) with err.
func failingBefore(src *source, n int64, err error) *stubConnector {
	c := src.connector()
	history := c.history
	c.history = func(ctx context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
		if req.From < bar(n).T {
			src.mu.Lock()
			src.requests = append(src.requests, marketdata.Range{From: req.From, To: req.To})
			src.mu.Unlock()
			return nil, err
		}
		return history(ctx, req)
	}
	return c
}

func addPending(t *testing.T, store *memStore, rs ...marketdata.Range) {
	t.Helper()
	for _, r := range rs {
		if err := store.AddGap(t.Context(), marketdata.Gap{
			ID: id.New(now), Series: series1m, Range: r, Reason: marketdata.GapDisconnect, Status: marketdata.GapPending,
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGapsMarkAGapTheSourceRefusesUnrecoverableAndBackfillTheNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{}
		refused, next := marketdata.Range{From: bar(5).T, To: bar(7).T}, marketdata.Range{From: bar(20).T, To: bar(22).T}
		addPending(t, store, refused, next)
		r := runGaps(t, store, failingBefore(src, 10, fmt.Errorf("HTTP 400: %w", marketdata.ErrRefused)))
		expectClosed(t, r, 20, 21)
		expectNotice(t, r, refused, marketdata.GapUnrecoverable)
		expectNotice(t, r, next, marketdata.GapBackfilled)
		if pending, _ := store.PendingGaps(t.Context()); len(pending) > 0 {
			t.Errorf("pending gaps %+v, want none", pending)
		}
	})
}

func TestGapsRetryAFailingGapOnItsOwnWithoutHoldingUpTheNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{}
		failing, next := marketdata.Range{From: bar(5).T, To: bar(7).T}, marketdata.Range{From: bar(20).T, To: bar(22).T}
		addPending(t, store, failing, next)
		r := runGaps(t, store, failingBefore(src, 10, errors.New("HTTP 503")))
		// No time has passed: the next gap did not wait for the failing one.
		expectClosed(t, r, 20, 21)
		expectNotice(t, r, next, marketdata.GapBackfilled)

		time.Sleep(time.Second) // the first backoff is at most 1 s
		synctest.Wait()
		src.mu.Lock()
		retried := slices.ContainsFunc(src.requests[1:], func(q marketdata.Range) bool { return q == failing })
		src.mu.Unlock()
		if !retried {
			t.Errorf("requests %+v, want the failing gap asked for again after its backoff", src.requests)
		}
		if pending, _ := store.PendingGaps(t.Context()); len(pending) != 1 || pending[0].Range != failing {
			t.Errorf("pending gaps %+v, want only the failing one", pending)
		}
	})
}

func TestGapsStartAfterTheNewestBarTheStreamDeliveredNotOneAChartLoadStored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, src := newMemStore(), &source{}
		storeBars(t, store, bar(993), bar(994)) // streamed before the stream stalled
		r := runGaps(t, store, src.connector())
		// A chart loads the newest bars while the stream is down, which stores
		// 995 to 999 without publishing them.
		if _, err := r.history.Candles(t.Context(), aaa, marketdata.TF1m, all, 10); err != nil {
			t.Fatal(err)
		}
		r.g.Resumed(series1m, "24x7", bar(994).T, bar(1000).T)
		expectClosed(t, r, 995, 996, 997, 998, 999)
		expectNotice(t, r, marketdata.Range{From: bar(995).T, To: bar(1000).T}, marketdata.GapBackfilled)
	})
}
