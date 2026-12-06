// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var atrDescriptor = Descriptor{
	ID: "atr", Name: "Average True Range", ShortName: "ATR",
	Category: CategoryVolatility,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 14, Min: 1, Max: 500},
	},
	Outputs:   []OutputDesc{{ID: "atr", Kind: OutputLine}},
	Pane:      PaneSeparate,
	WarmUp:    func(p Params) int { return p.Int("length") },
	Settle:    func(p Params) int { return settle(1 / float64(p.Int("length"))) },
	Reference: Reference{TALib: "ATR", Doc: "internal/indicator/docs/atr.md"},
	Version:   1,
}

type atrIndicator struct{ atr atr }

func newATR(p Params) Indicator { return &atrIndicator{newATROf(p.Int("length"))} }

func (a *atrIndicator) WarmUp() int { return a.atr.length }

func (a *atrIndicator) Update(b marketdata.Candle) Output { return output(a.atr.value(b)) }

func (a *atrIndicator) Close(b marketdata.Candle) Output { return output(a.atr.push(b)) }

func (a *atrIndicator) Snapshot() State { return *a }

func (a *atrIndicator) Restore(st State) error {
	c, ok := st.(atrIndicator)
	if !ok || c.atr.length != a.atr.length {
		return ErrState
	}
	*a = c
	return nil
}

// atr is the average true range, smoothed as Wilder does.
type atr struct {
	length int
	n      int     // closed bars, up to length+1
	prev   float64 // the last close
	atr    float64 // the sum of the true ranges until the seed, then the ATR
}

func newATROf(length int) atr { return atr{length: length} }

// push commits b and returns its ATR.
func (a *atr) push(b marketdata.Candle) float64 {
	v, next := a.step(b)
	a.prev, a.atr = b.C, next
	if a.n <= a.length {
		a.n++
	}
	return v
}

func (a *atr) value(b marketdata.Candle) float64 {
	v, _ := a.step(b)
	return v
}

// step returns the ATR at b and what the running value becomes if b closes,
// in TA-Lib's order of operations.
func (a *atr) step(b marketdata.Candle) (v, next float64) {
	if a.n == 0 {
		return nan, 0
	}
	tr := max(b.H-b.L, math.Abs(a.prev-b.H), math.Abs(b.L-a.prev))
	l := float64(a.length)
	switch {
	case a.n < a.length:
		return nan, a.atr + tr
	case a.n == a.length:
		v = (a.atr + tr) / l
	default:
		// The conversion rounds the product, so no platform fuses it with
		// the addition.
		v = (float64(a.atr*(l-1)) + tr) / l
	}
	return v, v
}
