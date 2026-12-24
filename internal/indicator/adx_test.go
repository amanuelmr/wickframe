// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

func TestADX_TheDIsHoldThroughAFlatStretch(t *testing.T) {
	t.Parallel()
	ind, err := indicator.Builtins.New("adx", map[string]any{"length": 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []marketdata.Candle{{H: 11, L: 9, C: 10}, {H: 12, L: 10, C: 11}, {H: 11.5, L: 8, C: 9}, {H: 10, L: 9, C: 9}} {
		ind.Close(b)
	}
	flat := marketdata.Candle{O: 9, H: 9, L: 9, C: 9}
	first := ind.Close(flat)
	// The smoothed true range halves each bar, passing 1e-14 after about 50.
	for i := range 100 {
		if got := ind.Close(flat); got[1] != first[1] || got[2] != first[2] {
			t.Fatalf("flat bar %d: DIs %v and %v, want %v and %v", i+2, got[1], got[2], first[1], first[2])
		}
	}
	if first[1] == 0 && first[2] == 0 {
		t.Fatal("the DIs are 0 before the flat stretch")
	}
}
