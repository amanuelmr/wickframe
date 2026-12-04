// SPDX-License-Identifier: AGPL-3.0-only

// Package indicatortest checks that an indicator computes the same values
// whichever path the bars take (06-indicators §6.3).
package indicatortest

import (
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// PathEquivalence checks, bit for bit, that newInd's indicators give bars the
// same outputs whether they are replayed with Close, sent live as several
// partial Updates and then Close, or replayed from a snapshot restored into a
// fresh indicator. It also checks that Update is idempotent, that it leaves
// the committed state as it was, and that a snapshot is unchanged by the
// Close calls after it and by being restored.
func PathEquivalence(t *testing.T, newInd func() indicator.Indicator, bars []marketdata.Candle) {
	t.Helper()
	at := []int{0, len(bars) / 3, len(bars) - 2}
	snaps := make(map[int]indicator.State)
	replay := newInd()
	want := make([]indicator.Output, len(bars))
	for i, b := range bars {
		want[i] = replay.Close(b)
		if slices.Contains(at, i) {
			snaps[i] = replay.Snapshot()
		}
	}

	live := newInd()
	for i, b := range bars {
		before := fmt.Sprintf("%v", live.Snapshot())
		var last indicator.Output
		for _, p := range Partials(b) {
			last = live.Update(p)
			same(t, "Update twice", i, last, live.Update(p))
		}
		if after := fmt.Sprintf("%v", live.Snapshot()); after != before {
			t.Fatalf("bar %d: Update changed the committed state", i)
		}
		got := live.Close(b)
		same(t, "live and replay", i, want[i], got)
		same(t, "the last Update and Close", i, last, got)
	}

	for k, s := range snaps {
		for range 2 {
			restored := newInd()
			if err := restored.Restore(s); err != nil {
				t.Fatalf("restoring the snapshot after bar %d: %v", k, err)
			}
			for i := k + 1; i < len(bars); i++ {
				same(t, "restored and replay", i, want[i], restored.Close(bars[i]))
			}
		}
	}
}

// Partials returns the ticks of a forming bar b, from its open to b itself:
// the high, low and close move inside b's range, and the volume grows.
func Partials(b marketdata.Candle) []marketdata.Candle {
	mid := b.L + (b.H-b.L)/2
	open, middle, low := b, b, b
	open.H, open.L, open.C, open.V = b.O, b.O, b.O, 0
	middle.H, middle.L, middle.C, middle.V = max(b.O, mid), min(b.O, mid), mid, b.V/3
	low.C, low.V = b.L, b.V/2
	return []marketdata.Candle{open, middle, low, b}
}

func same(t *testing.T, what string, i int, a, b indicator.Output) {
	t.Helper()
	for j := range a {
		if math.Float64bits(a[j]) != math.Float64bits(b[j]) {
			t.Fatalf("%s differ at bar %d, output %d: %v and %v", what, i, j, a[j], b[j])
		}
	}
}
