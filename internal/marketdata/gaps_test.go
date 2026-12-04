// SPDX-License-Identifier: AGPL-3.0-only

package marketdata_test

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

var series1m = marketdata.Series{InstrumentID: 1, TF: marketdata.TF1m}

// storedMinutes returns a memStore holding the 1m bars of series1m opening
// at the given minutes.
func storedMinutes(t *testing.T, minutes ...int64) *memStore {
	t.Helper()
	m := newMemStore()
	for _, i := range minutes {
		if err := m.UpsertCandles(t.Context(), []marketdata.Candle{{InstrumentID: 1, TF: marketdata.TF1m, T: i * minute, O: 1, H: 1, L: 1, C: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// runGaps runs Gaps over store until the test ends.
func runGaps(t *testing.T, store *memStore) *marketdata.Gaps {
	t.Helper()
	g := marketdata.NewGaps(store, store, clock.System{}, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = g.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return g
}

func pendingRanges(t *testing.T, store *memStore) []marketdata.Range {
	t.Helper()
	synctest.Wait()
	gaps, err := store.PendingGaps(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := make([]marketdata.Range, 0, len(gaps))
	for _, g := range gaps {
		if g.Reason != marketdata.GapDisconnect || g.Series != series1m {
			t.Errorf("gap %+v, want a disconnect gap of %+v", g, series1m)
		}
		out = append(out, g.Range)
	}
	return out
}

func TestGapsRecordExactlyTheBarsMissedBeforeTheFirstResumedBar(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := storedMinutes(t, 10, 11, 12)
		g := runGaps(t, store)
		// The resumed bar may already be stored when Gaps looks.
		if err := store.UpsertCandles(t.Context(), []marketdata.Candle{{InstrumentID: 1, TF: marketdata.TF1m, T: 17 * minute, O: 1, H: 1, L: 1, C: 1}}); err != nil {
			t.Fatal(err)
		}
		g.Resumed(series1m, 17*minute)
		want := []marketdata.Range{{From: 13 * minute, To: 17 * minute}}
		if diff := cmp.Diff(want, pendingRanges(t, store), cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("gaps (-want +got):\n%s", diff)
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
				store := storedMinutes(t, tt.stored...)
				runGaps(t, store).Resumed(series1m, tt.resumed*minute)
				if got := pendingRanges(t, store); len(got) > 0 {
					t.Errorf("gaps %+v, want none", got)
				}
			})
		})
	}
}
