// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
)

// FuzzBuiltins feeds every built-in valid candles of any size, with params
// chosen by the fuzzer, and checks that no output is infinite and that Update
// is idempotent and equals Close.
func FuzzBuiltins(f *testing.F) {
	f.Add([]byte{0, 1}, []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16})
	f.Add([]byte{255, 6}, make([]byte, 64))
	f.Fuzz(func(t *testing.T, choice, data []byte) {
		bars := candles(data)
		for _, d := range indicator.Builtins.Descriptors() {
			params := make(map[string]any)
			for i, p := range d.Params {
				c := 0
				if i < len(choice) {
					c = int(choice[i])
				}
				switch p.Kind {
				case indicator.ParamInt:
					// Short windows, so that the bars get past the warm-up.
					params[p.ID] = int(p.Min) + c%(min(int(p.Max-p.Min), 40)+1)
				case indicator.ParamNumber:
					params[p.ID] = p.Min + float64(c)/255*(p.Max-p.Min)
				case indicator.ParamSource:
					params[p.ID] = indicator.Sources[c%len(indicator.Sources)]
				case indicator.ParamChoice:
					params[p.ID] = p.Choices[c%len(p.Choices)]
				}
			}
			ind, err := indicator.Builtins.New(d.ID, params)
			if err != nil {
				t.Fatal(err)
			}
			for i, b := range bars {
				u1, u2, c := ind.Update(b), ind.Update(b), ind.Close(b)
				for j := range c {
					if math.IsInf(c[j], 0) {
						t.Fatalf("%s %v bar %d: output %d is %v", d.ID, params, i, j, c[j])
					}
					if math.Float64bits(u1[j]) != math.Float64bits(u2[j]) || math.Float64bits(u1[j]) != math.Float64bits(c[j]) {
						t.Fatalf("%s %v bar %d: Update %v, again %v, Close %v", d.ID, params, i, u1[j], u2[j], c[j])
					}
				}
			}
		}
	})
}

// candles builds a valid candle from each 16 bytes: a price from 1e-10 to
// 1e12, and an open, high, low and close around it.
func candles(data []byte) []marketdata.Candle {
	var bars []marketdata.Candle
	for ; len(data) >= 16; data = data[16:] {
		a, b := binary.LittleEndian.Uint64(data), binary.LittleEndian.Uint64(data[8:])
		p := (1 + float64(a>>40)/(1<<24)) * math.Pow(10, float64(a%23)-10)
		frac := func(shift uint) float64 { return float64(b>>shift&0xffff) / 0xffff }
		o, c := p*(1+frac(0)/10), p*(1+frac(16)/10)
		bars = append(bars, marketdata.Candle{
			T: int64(len(bars)) * 60_000,
			O: o, C: c,
			H: max(o, c) * (1 + frac(32)/10),
			L: min(o, c) * (1 - frac(48)/2),
			V: float64(a >> 8 & 0xffffff),
		})
	}
	return bars
}
