// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"math"
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// Worked by hand from TA-Lib's SAR with acceleration 0.02 and maximum 0.2.
func TestSAR_FRIND02_ReversesAsTALibDoes(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		params map[string]any
		bars   [][2]float64 // high, low
		wants  []float64
	}{
		{"long first, then both reversals", nil, [][2]float64{{10, 8}, {11, 9}, {12, 10}, {10.5, 8}, {11, 7}, {12, 11}}, []float64{
			math.NaN(),
			8,    // long from the first bar's low
			8.06, // 8 + 0.02·(11 − 8)
			12,   // the low reached 8.2176: short, from the extreme point 12
			12,   // held at the highs of this bar and the one before
			7,    // the high reached 11.8: long, from the extreme point 7
		}},
		{"an equal high on the second bar reverses at once", nil, [][2]float64{{10, 8}, {10, 6}}, []float64{
			math.NaN(),
			6, // short from 10, which the high reaches: long from the extreme point 6
		}},
		{"short first", nil, [][2]float64{{10, 8}, {9.5, 6}, {9, 5}}, []float64{
			math.NaN(),
			10,   // the low fell further than the high: short from the first bar's high
			9.92, // 10 + 0.02·(6 − 10)
		}},
		{"a low that only reaches the SAR reverses", map[string]any{"acceleration": 0.25, "maximum": 0.5}, [][2]float64{{10, 8}, {12, 9}, {13, 9}}, []float64{
			math.NaN(),
			8,
			13, // 8 + 0.25·(12 − 8) = 9, which the low reaches: short from 12, held at this bar's high
		}},
	} {
		ind, err := indicator.Builtins.New("sar", tt.params)
		if err != nil {
			t.Fatal(err)
		}
		for i, b := range tt.bars {
			got := ind.Close(marketdata.Candle{H: b[0], L: b[1], O: b[1], C: b[0]})[0]
			if want := tt.wants[i]; math.IsNaN(got) != math.IsNaN(want) || math.Abs(got-want) > 1e-12 {
				t.Errorf("%s bar %d: %v, want %v", tt.name, i, got, want)
			}
		}
	}
}
