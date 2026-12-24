// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var adxDescriptor = Descriptor{
	ID: "adx", Name: "Average Directional Index", ShortName: "ADX",
	Category: CategoryTrend,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 14, Min: 2, Max: 500},
	},
	Outputs: []OutputDesc{
		{ID: "adx", Kind: OutputLine}, {ID: "plusDI", Kind: OutputLine}, {ID: "minusDI", Kind: OutputLine},
	},
	Pane:   PaneSeparate,
	Range:  &[2]float64{0, 100},
	WarmUp: func(p Params) int { return 2*p.Int("length") - 1 },
	// The directional indicators settle as Wilder smoothing does, and ADX,
	// which smooths them in turn, after its own settle period.
	Settle: func(p Params) int {
		n := p.Int("length")
		return 2*settle(1/float64(n)) - (n - 1)
	},
	Reference: Reference{TALib: "ADX, PLUS_DI, MINUS_DI", Doc: "internal/indicator/docs/adx.md"},
	Version:   1,
}

type adx struct {
	length int
	n      int // closed bars, up to 2·length
	// The last closed bar's high, low and close.
	high, low, close float64
	// The sums of +DM, −DM and true range until length-1 bars after the
	// first, then their Wilder smoothings.
	plus, minus, tr float64
	adx             float64 // the sum of DX until the seed, then ADX
}

func newADX(p Params) Indicator { return &adx{length: p.Int("length")} }

func (a *adx) WarmUp() int { return 2*a.length - 1 }

func (a *adx) Update(b marketdata.Candle) Output {
	out, _ := a.step(b)
	return out
}

func (a *adx) Close(b marketdata.Candle) Output {
	out, next := a.step(b)
	*a = next
	return out
}

// step returns the outputs at b and the state once b closes, in TA-Lib's
// order of operations. A directional indicator with no true range is 0, and
// a bar whose DX has no denominator leaves ADX as it was, as in TA-Lib.
func (a *adx) step(b marketdata.Candle) (Output, adx) {
	out, s := Output{nan, nan, nan, nan, nan}, *a
	s.high, s.low, s.close = b.H, b.L, b.C
	if s.n < 2*s.length {
		s.n++
	}
	if a.n == 0 {
		return out, s
	}
	up, down := b.H-a.high, a.low-b.L
	var plus, minus float64
	switch {
	case down > 0 && up < down:
		minus = down
	case up > 0 && up > down:
		plus = up
	}
	tr := max(b.H-b.L, math.Abs(b.H-a.close), math.Abs(b.L-a.close))
	l := float64(a.length)
	if a.n < a.length {
		s.plus, s.minus, s.tr = a.plus+plus, a.minus+minus, a.tr+tr
		return out, s
	}
	s.plus = a.plus - a.plus/l + plus
	s.minus = a.minus - a.minus/l + minus
	s.tr = a.tr - a.tr/l + tr
	var pdi, mdi float64
	if s.tr != 0 {
		pdi, mdi = 100*(s.plus/s.tr), 100*(s.minus/s.tr)
	}
	out[1], out[2] = pdi, mdi
	dx, ok := 0.0, false
	if t := pdi + mdi; s.tr != 0 && t != 0 {
		dx, ok = 100*(math.Abs(mdi-pdi)/t), true
	}
	switch {
	case a.n < 2*a.length-1:
		if ok {
			s.adx = a.adx + dx
		}
	case a.n == 2*a.length-1:
		if ok {
			s.adx = a.adx + dx
		}
		s.adx /= l
		out[0] = s.adx
	default:
		if ok {
			// The conversion rounds the product, so no platform fuses it with
			// the addition.
			s.adx = (float64(a.adx*(l-1)) + dx) / l
		}
		out[0] = s.adx
	}
	return out, s
}

func (a *adx) Snapshot() State { return *a }

func (a *adx) Restore(st State) error {
	c, ok := st.(adx)
	if !ok || c.length != a.length {
		return ErrState
	}
	*a = c
	return nil
}
