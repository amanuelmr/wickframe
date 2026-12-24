// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import "github.com/amanuelmr/wickframe/internal/marketdata"

var willrDescriptor = Descriptor{
	ID: "willr", Name: "Williams %R", ShortName: "%R",
	Category: CategoryMomentum,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 14, Min: 2, Max: 500},
	},
	Outputs:   []OutputDesc{{ID: "r", Kind: OutputLine}},
	Pane:      PaneSeparate,
	Levels:    []float64{-20, -80},
	Range:     &[2]float64{-100, 0},
	WarmUp:    func(p Params) int { return p.Int("length") - 1 },
	Settle:    func(Params) int { return 0 },
	Reference: Reference{TALib: "WILLR", Doc: "internal/indicator/docs/willr.md"},
	Version:   1,
}

type willr struct{ w extremes }

func newWillR(p Params) Indicator { return &willr{newExtremes(p.Int("length"))} }

func (r *willr) WarmUp() int { return r.w.length - 1 }

func (r *willr) Update(b marketdata.Candle) Output { return output(r.value(b)) }

func (r *willr) Close(b marketdata.Candle) Output {
	v := r.value(b)
	r.w.push(b)
	return output(v)
}

// value is computed in TA-Lib's order of operations, and is 0 over a window
// with no range, as TA-Lib's is.
func (r *willr) value(b marketdata.Candle) float64 {
	hi, lo, ok := r.w.with(b)
	if !ok {
		return nan
	}
	if d := (hi - lo) / -100; d != 0 {
		return (hi - b.C) / d
	}
	return 0
}

func (r *willr) Snapshot() State { return willr{r.w.clone()} }

func (r *willr) Restore(st State) error {
	c, ok := st.(willr)
	if !ok || c.w.length != r.w.length {
		return ErrState
	}
	r.w.restore(c.w)
	return nil
}
