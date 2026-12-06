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
		length int
		want   int
	}{
		{"sma", 20, 0},
		{"ema", 1, 0},
		{"ema", 50, 691},
		{"rsi", 14, 373},
		{"wma", 20, 0},
		{"vwma", 20, 0},
	} {
		d, _ := indicator.Builtins.Lookup(tt.id)
		p, _ := d.Resolve(map[string]any{"length": tt.length})
		alpha := 2 / float64(tt.length+1)
		if tt.id == "rsi" {
			alpha = 1 / float64(tt.length)
		}
		n := d.Settle(p)
		if n != tt.want {
			t.Errorf("%s %d: settle %d, want %d", tt.id, tt.length, n, tt.want)
		}
		if n > 0 && (math.Pow(1-alpha, float64(n)) >= 1e-12 || math.Pow(1-alpha, float64(n-1)) < 1e-12) {
			t.Errorf("%s %d: settle %d is not the least n with (1−α)^n < 1e-12", tt.id, tt.length, n)
		}
	}
}
