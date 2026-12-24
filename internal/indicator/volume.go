// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import "github.com/amanuelmr/wickframe/internal/marketdata"

var volumeDescriptor = Descriptor{
	ID: "volume", Name: "Volume", ShortName: "Vol",
	Category: CategoryVolume,
	Params: []Param{
		{ID: "length", Title: "MA length", Help: "0 draws no moving average.", Kind: ParamInt, Default: 20, Min: 0, Max: 1000},
	},
	Outputs:   []OutputDesc{{ID: "volume", Kind: OutputVolume}, {ID: "ma", Kind: OutputLine}},
	Pane:      PaneSeparate,
	WarmUp:    func(p Params) int { return max(p.Int("length")-1, 0) },
	Settle:    func(Params) int { return 0 },
	Reference: Reference{TALib: "SMA", Doc: "internal/indicator/docs/volume.md"},
	Version:   1,
}

type volume struct{ ma sma }

func newVolume(p Params) Indicator { return &volume{newSMAOf(p.Int("length"))} }

func (v *volume) WarmUp() int { return max(v.ma.length-1, 0) }

func (v *volume) Update(b marketdata.Candle) Output {
	if v.ma.length == 0 {
		return Output{b.V, nan, nan, nan, nan}
	}
	return Output{b.V, v.ma.value(b.V), nan, nan, nan}
}

func (v *volume) Close(b marketdata.Candle) Output {
	if v.ma.length == 0 {
		return Output{b.V, nan, nan, nan, nan}
	}
	return Output{b.V, v.ma.push(b.V), nan, nan, nan}
}

func (v *volume) Snapshot() State { return volume{v.ma.clone()} }

func (v *volume) Restore(st State) error {
	c, ok := st.(volume)
	if !ok || c.ma.length != v.ma.length {
		return ErrState
	}
	v.ma.restore(c.ma)
	return nil
}
