// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var hmaDescriptor = Descriptor{
	ID: "hma", Name: "Hull Moving Average", ShortName: "HMA",
	Category: CategoryMovingAverage,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 9, Min: 2, Max: 1000},
		{ID: "source", Title: "Source", Kind: ParamSource, Default: SourceClose},
	},
	Outputs:   []OutputDesc{{ID: "hma", Kind: OutputLine}},
	Pane:      PaneOverlay,
	WarmUp:    func(p Params) int { return p.Int("length") - 1 + hmaSmoothing(p.Int("length")) - 1 },
	Settle:    func(Params) int { return 0 },
	Reference: Reference{TALib: "HMA", Doc: "internal/indicator/docs/hma.md"},
	Version:   1,
}

// hmaSmoothing is the length of the WMA that smooths the difference,
// round(√length).
func hmaSmoothing(length int) int { return int(math.Round(math.Sqrt(float64(length)))) }

type hma struct {
	source           Source
	half, full, diff wma // over length/2 and length bars, and the smoothing
}

func newHMA(p Params) Indicator {
	l := p.Int("length")
	return &hma{source: p.Source("source"), half: newWMAOf(l / 2), full: newWMAOf(l), diff: newWMAOf(hmaSmoothing(l))}
}

func (h *hma) WarmUp() int { return h.full.length - 1 + h.diff.length - 1 }

func (h *hma) Update(b marketdata.Candle) Output {
	x := h.source.Price(b)
	d := 2*h.half.value(x) - h.full.value(x)
	if math.IsNaN(d) {
		return output(nan)
	}
	return output(h.diff.value(d))
}

func (h *hma) Close(b marketdata.Candle) Output {
	x := h.source.Price(b)
	d := 2*h.half.push(x) - h.full.push(x)
	if math.IsNaN(d) {
		return output(nan)
	}
	return output(h.diff.push(d))
}

func (h *hma) Snapshot() State { return hma{h.source, h.half.clone(), h.full.clone(), h.diff.clone()} }

func (h *hma) Restore(st State) error {
	c, ok := st.(hma)
	if !ok || c.source != h.source || c.full.length != h.full.length {
		return ErrState
	}
	h.half.restore(c.half)
	h.full.restore(c.full)
	h.diff.restore(c.diff)
	return nil
}
