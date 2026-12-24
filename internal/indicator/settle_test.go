// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"math"
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// Outputs warmUp+settle bars after any starting bar agree, within the
// reference tolerance, with those of a computation from the first bar.
func TestBuiltins_SettleBoundsTheStartingBarsInfluence(t *testing.T) {
	t.Parallel()
	for _, d := range indicator.Builtins.Descriptors() {
		for _, ds := range datasetNames {
			t.Run(d.ID+"/"+ds, func(t *testing.T) {
				t.Parallel()
				bars := dataset(t, ds)
				for _, ref := range references(t, d, ds) {
					p, _ := d.Resolve(ref.params)
					from0 := replay(t, d.ID, ref.params, bars)
					for _, start := range []int{1, 500, 1500} {
						later := replay(t, d.ID, ref.params, bars[start:])
						for i := start + d.WarmUp(p) + d.Settle(p); i < len(bars); i++ {
							got, want := later[i-start][ref.output], from0[i][ref.output]
							if !within(got, want, toleranceScale(d, bars[i])) {
								t.Fatalf("%v started at bar %d: bar %d is %.17g, from bar 0 %.17g", ref.params, start, i, got, want)
							}
						}
					}
				}
			})
		}
	}
}

func replay(t *testing.T, id string, params map[string]any, bars []marketdata.Candle) []indicator.Output {
	t.Helper()
	ind, err := indicator.Builtins.New(id, params)
	if err != nil {
		t.Fatal(err)
	}
	outs := make([]indicator.Output, len(bars))
	for i, b := range bars {
		outs[i] = ind.Close(b)
	}
	return outs
}

func TestSettle(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		id     string
		params map[string]any
		// The smoothing factor, and how many equal smoothings are chained; 0
		// for a finite window or parts that differ.
		alpha float64
		chain int
		want  int
	}{
		{"sma", map[string]any{"length": 20}, 0, 0, 0},
		{"ema", map[string]any{"length": 1}, 1, 1, 0},
		{"ema", map[string]any{"length": 50}, 2.0 / 51, 1, 691},
		{"rsi", map[string]any{"length": 14}, 1.0 / 14, 1, 373},
		{"wma", map[string]any{"length": 20}, 0, 0, 0},
		{"vwma", map[string]any{"length": 20}, 0, 0, 0},
		{"dema", map[string]any{"length": 50}, 2.0 / 51, 2, 1382},
		{"tema", map[string]any{"length": 50}, 2.0 / 51, 3, 2073},
		{"hma", map[string]any{"length": 20}, 0, 0, 0},
		{"bbands", map[string]any{"length": 20}, 0, 0, 0},
		{"atr", map[string]any{"length": 14}, 1.0 / 14, 1, 373},
		{"keltner", map[string]any{"length": 20}, 2.0 / 21, 1, 277}, // the EMA settles last
		{"keltner", map[string]any{"length": 2, "atrLength": 14}, 1.0 / 14, 1, 373},
		{"donchian", map[string]any{"length": 20}, 0, 0, 0},
		{"stoch", map[string]any{}, 0, 0, 0},
		{"cci", map[string]any{}, 0, 0, 0},
		{"willr", map[string]any{}, 0, 0, 0},
		// The slow EMA settles at 25 + 360, the signal 124 after, less the warm-up of 33.
		{"macd", map[string]any{}, 0, 0, 476},
		// Wilder smoothing twice from the first DI at bar 14, less the warm-up of 27.
		{"adx", map[string]any{}, 0, 0, 733},
	} {
		d, _ := indicator.Builtins.Lookup(tt.id)
		p, _ := d.Resolve(tt.params)
		n := d.Settle(p)
		if n != tt.want {
			t.Errorf("%s %v: settle %d, want %d", tt.id, tt.params, n, tt.want)
		}
		// Each smoothing in the chain settles in the least m with (1−α)^m < 1e-12.
		if m := n / max(tt.chain, 1); m > 0 && tt.chain > 0 && (math.Pow(1-tt.alpha, float64(m)) >= 1e-12 || math.Pow(1-tt.alpha, float64(m-1)) < 1e-12) {
			t.Errorf("%s %v: settle %d is not %d times the least m with (1−α)^m < 1e-12", tt.id, tt.params, n, tt.chain)
		}
	}
}
