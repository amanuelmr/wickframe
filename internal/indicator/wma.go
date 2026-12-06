// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"
	"slices"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var wmaDescriptor = Descriptor{
	ID: "wma", Name: "Weighted Moving Average", ShortName: "WMA",
	Category: CategoryMovingAverage,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 9, Min: 1, Max: 1000},
		{ID: "source", Title: "Source", Kind: ParamSource, Default: SourceClose},
	},
	Outputs:   []OutputDesc{{ID: "wma", Kind: OutputLine}},
	Pane:      PaneOverlay,
	WarmUp:    func(p Params) int { return p.Int("length") - 1 },
	Settle:    func(Params) int { return 0 },
	Reference: Reference{TALib: "WMA", Doc: "internal/indicator/docs/wma.md"},
	Version:   1,
}

type wmaIndicator struct {
	source Source
	wma    wma
}

func newWMA(p Params) Indicator {
	return &wmaIndicator{source: p.Source("source"), wma: newWMAOf(p.Int("length"))}
}

func (w *wmaIndicator) WarmUp() int { return w.wma.length - 1 }

func (w *wmaIndicator) Update(b marketdata.Candle) Output {
	return output(w.wma.value(w.source.price(b)))
}

func (w *wmaIndicator) Close(b marketdata.Candle) Output {
	return output(w.wma.push(w.source.price(b)))
}

func (w *wmaIndicator) Snapshot() State { return wmaIndicator{w.source, w.wma.clone()} }

func (w *wmaIndicator) Restore(st State) error {
	c, ok := st.(wmaIndicator)
	if !ok || c.source != w.source || c.wma.length != w.wma.length {
		return ErrState
	}
	w.wma.restore(c.wma)
	return nil
}

// wma is a weighted moving average of a series of values, the newest weighted
// length and the oldest 1.
type wma struct {
	length int
	ring   []float64 // the last length closed values
	next   int       // the ring slot of the next closed value
	n      int       // closed values, up to length-1
	// The sum, and the weighted sum, of the last length-1 closed values,
	// weighted length-1 for the newest down to 1.
	total, weighted neumaier
}

func newWMAOf(length int) wma {
	return wma{length: length, ring: make([]float64, length)}
}

func (w *wma) value(x float64) float64 {
	if w.n < w.length-1 {
		return nan
	}
	l := float64(w.length)
	return w.weighted.addProduct(l, x).value() / (l * (l + 1) / 2)
}

// push commits x and returns its WMA. Every older value loses one weight,
// which drops the one leaving the window, and x joins with weight length-1.
func (w *wma) push(x float64) float64 {
	v := w.value(x)
	w.ring[w.next] = x
	w.next = (w.next + 1) % w.length
	w.weighted = w.weighted.sub(w.total).addProduct(float64(w.length-1), x)
	// The ring slot after x holds the value leaving the window, or 0 while
	// the ring fills.
	w.total = w.total.add(x).add(-w.ring[w.next])
	if w.n < w.length-1 {
		w.n++
	}
	return v
}

func (w *wma) clone() wma {
	c := *w
	c.ring = slices.Clone(w.ring)
	return c
}

func (w *wma) restore(c wma) {
	ring := w.ring
	*w = c
	w.ring = ring
	copy(w.ring, c.ring)
}

// addProduct adds a·b exactly: the product and its rounding error.
func (k neumaier) addProduct(a, b float64) neumaier {
	// The conversion rounds the product, so no platform fuses it with the
	// addition and leaves the error term describing another sum.
	p := float64(a * b)
	return k.add(p).add(math.FMA(a, b, -p))
}

// sub subtracts another compensated sum, both of its parts.
func (k neumaier) sub(o neumaier) neumaier { return k.add(-o.s).add(-o.c) }
