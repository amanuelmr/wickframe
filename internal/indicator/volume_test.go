// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"math"
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

func TestVolume_ALengthOfZeroDrawsNoAverage(t *testing.T) {
	t.Parallel()
	ind, err := indicator.Builtins.New("volume", map[string]any{"length": 0})
	if err != nil {
		t.Fatal(err)
	}
	if ind.WarmUp() != 0 {
		t.Errorf("WarmUp() = %d, want 0", ind.WarmUp())
	}
	for _, v := range []float64{3, 5} {
		if got := ind.Close(marketdata.Candle{V: v}); got[0] != v || !math.IsNaN(got[1]) {
			t.Errorf("volume %v: %v, want it and no average", v, got[:2])
		}
	}
}
