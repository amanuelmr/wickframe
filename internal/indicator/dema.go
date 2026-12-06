// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var demaDescriptor = Descriptor{
	ID: "dema", Name: "Double Exponential Moving Average", ShortName: "DEMA",
	Category: CategoryMovingAverage,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 9, Min: 1, Max: 1000},
		{ID: "source", Title: "Source", Kind: ParamSource, Default: SourceClose},
	},
	Outputs:   []OutputDesc{{ID: "dema", Kind: OutputLine}},
	Pane:      PaneOverlay,
	WarmUp:    func(p Params) int { return 2 * (p.Int("length") - 1) },
	Settle:    func(p Params) int { return 2 * settle(2/float64(p.Int("length")+1)) },
	Reference: Reference{TALib: "DEMA", Doc: "internal/indicator/docs/dema.md"},
	Version:   1,
}

func newDEMA(p Params) Indicator { return newEMAChain(p, 2) }

// emaChain is DEMA or TEMA: an EMA of the source, an EMA of that, and for
// TEMA an EMA of the second, each starting at the first value of the one
// before.
type emaChain struct {
	source Source
	depth  int
	emas   [3]ema
}

func newEMAChain(p Params, depth int) *emaChain {
	e := newEMAOf(p.Int("length"))
	return &emaChain{source: p.Source("source"), depth: depth, emas: [3]ema{e, e, e}}
}

func (c *emaChain) WarmUp() int { return c.depth * (c.emas[0].length - 1) }

func (c *emaChain) Update(b marketdata.Candle) Output {
	return output(c.step(c.source.price(b), false))
}

func (c *emaChain) Close(b marketdata.Candle) Output {
	return output(c.step(c.source.price(b), true))
}

func (c *emaChain) step(x float64, commit bool) float64 {
	var v [3]float64
	for i := range c.depth {
		if commit {
			x = c.emas[i].push(x)
		} else {
			x = c.emas[i].value(x)
		}
		if math.IsNaN(x) {
			return nan
		}
		v[i] = x
	}
	if c.depth == 2 {
		return 2*v[0] - v[1]
	}
	// In TA-Lib's order. The conversions round the products, so no platform
	// fuses them with the subtraction.
	return float64(3*v[0]) - float64(3*v[1]) + v[2]
}

func (c *emaChain) Snapshot() State { return *c }

func (c *emaChain) Restore(st State) error {
	s, ok := st.(emaChain)
	if !ok || s.depth != c.depth || s.source != c.source || s.emas[0].length != c.emas[0].length {
		return ErrState
	}
	*c = s
	return nil
}
