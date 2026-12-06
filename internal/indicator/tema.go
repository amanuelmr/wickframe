// SPDX-License-Identifier: AGPL-3.0-only

package indicator

var temaDescriptor = Descriptor{
	ID: "tema", Name: "Triple Exponential Moving Average", ShortName: "TEMA",
	Category: CategoryMovingAverage,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 9, Min: 1, Max: 1000},
		{ID: "source", Title: "Source", Kind: ParamSource, Default: SourceClose},
	},
	Outputs:   []OutputDesc{{ID: "tema", Kind: OutputLine}},
	Pane:      PaneOverlay,
	WarmUp:    func(p Params) int { return 3 * (p.Int("length") - 1) },
	Settle:    func(p Params) int { return 3 * settle(2/float64(p.Int("length")+1)) },
	Reference: Reference{TALib: "TEMA", Doc: "internal/indicator/docs/tema.md"},
	Version:   1,
}

func newTEMA(p Params) Indicator { return newEMAChain(p, 3) }
