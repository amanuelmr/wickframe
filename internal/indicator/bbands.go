// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"
	"slices"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var bbandsDescriptor = Descriptor{
	ID: "bbands", Name: "Bollinger Bands", ShortName: "BB",
	Category: CategoryVolatility,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 20, Min: 1, Max: 1000},
		{ID: "mult", Title: "Standard deviations", Kind: ParamNumber, Default: 2.0, Min: 0.1, Max: 10},
		{ID: "source", Title: "Source", Kind: ParamSource, Default: SourceClose},
	},
	Outputs: []OutputDesc{
		{ID: "upper", Kind: OutputLine}, {ID: "middle", Kind: OutputLine}, {ID: "lower", Kind: OutputLine},
	},
	Pane:      PaneOverlay,
	WarmUp:    func(p Params) int { return p.Int("length") - 1 },
	Settle:    func(Params) int { return 0 },
	Reference: Reference{TALib: "BBANDS", Doc: "internal/indicator/docs/bbands.md"},
	Version:   1,
}

type bbands struct {
	length int
	mult   float64
	source Source
	ring   []float64 // the last length closed prices
	next   int       // the ring slot of the next closed price
	n      int       // closed bars, up to length-1
	// The mean of the last length-1 closed prices, and the sum of their
	// squared deviations from it.
	mean, m2 float64
}

func newBBands(p Params) Indicator {
	l := p.Int("length")
	return &bbands{length: l, mult: p.Float("mult"), source: p.Source("source"), ring: make([]float64, l)}
}

func (b *bbands) WarmUp() int { return b.length - 1 }

func (b *bbands) Update(c marketdata.Candle) Output { return b.value(b.source.price(c)) }

func (b *bbands) Close(c marketdata.Candle) Output {
	x := b.source.price(c)
	out := b.value(x)
	b.ring[b.next] = x
	b.next = (b.next + 1) % b.length
	if b.n < b.length-1 {
		b.n++
	}
	// Two passes over the window, at O(length) per closed bar: a running sum
	// of squares cancels to noise on a flat window, and sliding updates keep
	// the error of a large price after it has left.
	var sum neumaier
	for i := range b.n {
		sum = sum.add(b.at(i))
	}
	b.mean, b.m2 = 0, 0
	if b.n > 0 {
		b.mean = sum.value() / float64(b.n)
	}
	for i := range b.n {
		d := b.at(i) - b.mean
		b.m2 += float64(d * d)
	}
	return out
}

// at returns the i-th newest closed price.
func (b *bbands) at(i int) float64 {
	return b.ring[(b.next-1-i+2*b.length)%b.length]
}

// value adds x to the window's mean and squared deviations in one Welford
// step, which loses nothing to cancellation. The conversions round each
// product, so no platform fuses it with the addition after it.
func (b *bbands) value(x float64) Output {
	if b.n < b.length-1 {
		return Output{nan, nan, nan, nan, nan}
	}
	l := float64(b.length)
	d := x - b.mean
	mean := b.mean + d/l
	m2 := b.m2 + float64(d*(x-mean))
	w := float64(b.mult * math.Sqrt(m2/l))
	return Output{mean + w, mean, mean - w, nan, nan}
}

func (b *bbands) Snapshot() State {
	c := *b
	c.ring = slices.Clone(b.ring)
	return c
}

func (b *bbands) Restore(st State) error {
	c, ok := st.(bbands)
	if !ok || c.length != b.length || c.mult != b.mult || c.source != b.source {
		return ErrState
	}
	ring := b.ring
	*b = c
	b.ring = ring
	copy(b.ring, c.ring)
	return nil
}
