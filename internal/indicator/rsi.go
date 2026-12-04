// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import "github.com/amanuelmr/wickframe/internal/marketdata"

var rsiDescriptor = Descriptor{
	ID: "rsi", Name: "Relative Strength Index", ShortName: "RSI",
	Category: CategoryMomentum,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 14, Min: 2, Max: 500},
		{ID: "source", Title: "Source", Kind: ParamSource, Default: SourceClose},
	},
	Outputs:   []OutputDesc{{ID: "rsi", Kind: OutputLine}},
	Pane:      PaneSeparate,
	Levels:    []float64{30, 70},
	Range:     &[2]float64{0, 100},
	WarmUp:    func(p Params) int { return p.Int("length") },
	Settle:    func(p Params) int { return settle(1 / float64(p.Int("length"))) },
	Reference: Reference{TALib: "RSI", Doc: "internal/indicator/docs/rsi.md"},
	Version:   1,
}

type rsi struct {
	length     int
	source     Source
	inv        float64 // 1/length
	n          int     // closed bars, up to length+1
	prev       float64 // the last closed price
	gain, loss float64 // sums until the seed, then Wilder averages
}

func newRSI(p Params) Indicator {
	l := p.Int("length")
	return &rsi{length: l, source: p.Source("source"), inv: 1 / float64(l)}
}

func (r *rsi) WarmUp() int { return r.length }

func (r *rsi) Update(b marketdata.Candle) Output {
	v, _, _ := r.step(r.source.price(b))
	return output(v)
}

func (r *rsi) Close(b marketdata.Candle) Output {
	x := r.source.price(b)
	v, gain, loss := r.step(x)
	r.prev, r.gain, r.loss = x, gain, loss
	if r.n <= r.length {
		r.n++
	}
	return output(v)
}

// step returns the RSI for price x and what the gain and loss would become if
// x closed, in TA-Lib's order of operations.
func (r *rsi) step(x float64) (v, gain, loss float64) {
	if r.n == 0 {
		return nan, 0, 0
	}
	d := x - r.prev
	g := max(d, 0)
	l := g - d
	switch {
	case r.n < r.length:
		return nan, r.gain + g, r.loss + l
	case r.n == r.length:
		gain, loss = (r.gain+g)*r.inv, (r.loss+l)*r.inv
	default:
		// The conversions round each product, so no platform fuses it with
		// the addition.
		m := float64(r.length - 1)
		gain = (float64(r.gain*m) + g) * r.inv
		loss = (float64(r.loss*m) + l) * r.inv
	}
	if t := gain + loss; t > 0 {
		return 100 * (gain / t), gain, loss
	}
	// No gain and no loss: the neutral 50, as TA-Lib answers since 0.8.
	return 50, gain, loss
}

func (r *rsi) Snapshot() State { return *r }

func (r *rsi) Restore(st State) error {
	c, ok := st.(rsi)
	if !ok || c.length != r.length || c.source != r.source {
		return ErrState
	}
	*r = c
	return nil
}
