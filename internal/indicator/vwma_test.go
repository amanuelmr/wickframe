// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"math"
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

func TestVWMA_AWindowWithoutVolumeHasNoValue(t *testing.T) {
	t.Parallel()
	ind, err := indicator.Builtins.New("vwma", map[string]any{"length": 3})
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct{ close, volume, want float64 }{
		{10, 0.1, math.NaN()},
		{20, 0, math.NaN()},
		{30, 0, 10},
		{40, 0, math.NaN()},
		{50, 0.3, 50},
		{60, 0.1, 52.5},
		// The volume sum comes back from 2.7e23 to 2.8e-11, not 0.
		{1, 283580, 283601 / 283580.4},
		{1, 2.66591e+23, 1},
		{1, 0.665832, 1},
		{1, 0, 1},
		{1, 0, 1},
		{1, 0, math.NaN()},
	} {
		got := ind.Close(marketdata.Candle{C: c.close, V: c.volume})[0]
		if math.IsNaN(got) != math.IsNaN(c.want) || !math.IsNaN(c.want) && math.Abs(got-c.want) > 1e-12 {
			t.Errorf("bar %d: got %v, want %v", i, got, c.want)
		}
	}
}
