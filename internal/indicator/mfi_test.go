// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"math"
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

func TestMFI_AWindowWithoutFlowIsNeutral(t *testing.T) {
	t.Parallel()
	ind, err := indicator.Builtins.New("mfi", map[string]any{"length": 2})
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct{ close, volume, want float64 }{
		{1e-6, 0.5, math.NaN()},
		{1e-6, 0.5, math.NaN()},
		{1e-6, 0.5, 50}, // unchanged: no flow either way
		{2e-6, 0.5, 100},
		{1e-6, 0.5, 100.0 / 1.5}, // 1e-6 rose and 0.5e-6 fell, less than 1 in all, which TA-Lib makes 0
		{1e-6, 0.5, 0},           // only the fall is left
		{1e-6, 0.5, 50},
	} {
		got := ind.Close(marketdata.Candle{H: c.close, L: c.close, C: c.close, V: c.volume})[0]
		if !same(got, c.want) && math.Abs(got-c.want) > 1e-9 {
			t.Errorf("bar %d: %v, want %v", i, got, c.want)
		}
	}
}

func same(a, b float64) bool { return a == b || math.IsNaN(a) && math.IsNaN(b) }
