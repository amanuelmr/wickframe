// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import "github.com/amanuelmr/wickframe/internal/marketdata"

var ichimokuDescriptor = Descriptor{
	ID: "ichimoku", Name: "Ichimoku Cloud", ShortName: "Ichimoku",
	Category: CategoryTrend,
	Params: []Param{
		{ID: "conversion", Title: "Conversion line length", Kind: ParamInt, Default: 9, Min: 1, Max: 500},
		{ID: "base", Title: "Base line length", Kind: ParamInt, Default: 26, Min: 1, Max: 500},
		{ID: "spanB", Title: "Leading span B length", Kind: ParamInt, Default: 52, Min: 1, Max: 500},
		{ID: "displacement", Title: "Displacement", Kind: ParamInt, Default: 26, Min: 1, Max: 500},
	},
	// The leading spans are drawn displacement−1 bars ahead and the lagging
	// span as many behind, from the bar they are computed at.
	Outputs: []OutputDesc{
		{ID: "conversion", Kind: OutputLine},
		{ID: "base", Kind: OutputLine},
		{ID: "spanA", Kind: OutputLine, Shift: &Shift{Param: "displacement", Sign: 1}},
		{ID: "spanB", Kind: OutputLine, Shift: &Shift{Param: "displacement", Sign: 1}},
		{ID: "lagging", Kind: OutputLine, Shift: &Shift{Param: "displacement", Sign: -1}},
	},
	Pane:      PaneOverlay,
	WarmUp:    func(p Params) int { return max(p.Int("conversion"), p.Int("base"), p.Int("spanB")) - 1 },
	Settle:    func(Params) int { return 0 },
	Reference: Reference{Doc: "internal/indicator/docs/ichimoku.md"},
	Version:   1,
}

type ichimoku struct{ conversion, base, spanB extremes }

func newIchimoku(p Params) Indicator {
	return &ichimoku{newExtremes(p.Int("conversion")), newExtremes(p.Int("base")), newExtremes(p.Int("spanB"))}
}

func (i *ichimoku) WarmUp() int {
	return max(i.conversion.length, i.base.length, i.spanB.length) - 1
}

func (i *ichimoku) Update(b marketdata.Candle) Output { return i.value(b) }

func (i *ichimoku) Close(b marketdata.Candle) Output {
	out := i.value(b)
	i.conversion.push(b)
	i.base.push(b)
	i.spanB.push(b)
	return out
}

func (i *ichimoku) value(b marketdata.Candle) Output {
	conversion, base, spanB := mid(&i.conversion, b), mid(&i.base, b), mid(&i.spanB, b)
	return Output{conversion, base, (conversion + base) / 2, spanB, b.C}
}

// mid is the middle of the window's range at b, or NaN before it is full.
func mid(e *extremes, b marketdata.Candle) float64 {
	hi, lo, ok := e.with(b)
	if !ok {
		return nan
	}
	return (hi + lo) / 2
}

func (i *ichimoku) Snapshot() State {
	return ichimoku{i.conversion.clone(), i.base.clone(), i.spanB.clone()}
}

func (i *ichimoku) Restore(st State) error {
	c, ok := st.(ichimoku)
	if !ok || c.conversion.length != i.conversion.length || c.base.length != i.base.length || c.spanB.length != i.spanB.length {
		return ErrState
	}
	i.conversion.restore(c.conversion)
	i.base.restore(c.base)
	i.spanB.restore(c.spanB)
	return nil
}
