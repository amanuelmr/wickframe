// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"slices"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var vwmaDescriptor = Descriptor{
	ID: "vwma", Name: "Volume-Weighted Moving Average", ShortName: "VWMA",
	Category: CategoryMovingAverage,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 20, Min: 1, Max: 1000},
		{ID: "source", Title: "Source", Kind: ParamSource, Default: SourceClose},
	},
	Outputs:   []OutputDesc{{ID: "vwma", Kind: OutputLine}},
	Pane:      PaneOverlay,
	WarmUp:    func(p Params) int { return p.Int("length") - 1 },
	Settle:    func(Params) int { return 0 },
	Reference: Reference{TALib: "VWMA", Doc: "internal/indicator/docs/vwma.md"},
	Version:   1,
}

type vwma struct {
	length int
	source Source
	// The last length closed prices and volumes, and the slot of the next.
	prices, volumes []float64
	next            int
	n               int // closed bars, up to length-1
	// Over the last length-1 closed bars: the sums of price·volume and of
	// volume, and how many had any volume.
	pv, vol neumaier
	traded  int
}

func newVWMA(p Params) Indicator {
	l := p.Int("length")
	return &vwma{length: l, source: p.Source("source"), prices: make([]float64, l), volumes: make([]float64, l)}
}

func (w *vwma) WarmUp() int { return w.length - 1 }

func (w *vwma) Update(b marketdata.Candle) Output {
	return output(w.value(w.source.Price(b), b.V))
}

func (w *vwma) Close(b marketdata.Candle) Output {
	x := w.source.Price(b)
	out := output(w.value(x, b.V))
	w.prices[w.next], w.volumes[w.next] = x, b.V
	w.next = (w.next + 1) % w.length
	// The slot after the new bar holds the bar leaving the window, or zeros
	// while the ring fills.
	gone, goneV := w.prices[w.next], w.volumes[w.next]
	w.pv = w.pv.addProduct(x, b.V).addProduct(-gone, goneV)
	w.vol = w.vol.add(b.V).add(-goneV)
	w.traded += traded(b.V) - traded(goneV)
	if w.n < w.length-1 {
		w.n++
	}
	return out
}

func (w *vwma) value(x, v float64) float64 {
	// A window without volume has no average; the sums would be 0/0, or
	// rounding residue over it.
	if w.n < w.length-1 || w.traded+traded(v) == 0 {
		return nan
	}
	return w.pv.addProduct(x, v).value() / w.vol.add(v).value()
}

func traded(v float64) int {
	if v > 0 {
		return 1
	}
	return 0
}

func (w *vwma) Snapshot() State {
	c := *w
	c.prices, c.volumes = slices.Clone(w.prices), slices.Clone(w.volumes)
	return c
}

func (w *vwma) Restore(st State) error {
	c, ok := st.(vwma)
	if !ok || c.length != w.length || c.source != w.source {
		return ErrState
	}
	prices, volumes := w.prices, w.volumes
	*w = c
	w.prices, w.volumes = prices, volumes
	copy(w.prices, c.prices)
	copy(w.volumes, c.volumes)
	return nil
}
