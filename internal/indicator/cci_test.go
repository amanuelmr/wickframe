// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

func TestCCI_AWindowOfEqualPricesIsZero(t *testing.T) {
	t.Parallel()
	ind, err := indicator.Builtins.New("cci", map[string]any{"length": 20})
	if err != nil {
		t.Fatal(err)
	}
	// Twenty of this price sum to a mean two units in the last place off it.
	const p = 47.788154
	var got float64
	for range 20 {
		got = ind.Close(marketdata.Candle{O: p, H: p, L: p, C: p})[0]
	}
	if got != 0 {
		t.Errorf("got %v, want 0", got)
	}
}
