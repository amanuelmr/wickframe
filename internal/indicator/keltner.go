// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var keltnerDescriptor = Descriptor{
	ID: "keltner", Name: "Keltner Channels", ShortName: "KC",
	Category: CategoryVolatility,
	Params: []Param{
		{ID: "length", Title: "EMA length", Kind: ParamInt, Default: 20, Min: 1, Max: 1000},
		{ID: "atrLength", Title: "ATR length", Kind: ParamInt, Default: 10, Min: 1, Max: 500},
		{ID: "mult", Title: "ATR multiplier", Kind: ParamNumber, Default: 2.0, Min: 0.1, Max: 10},
		{ID: "source", Title: "Source", Kind: ParamSource, Default: SourceClose},
	},
	Outputs: []OutputDesc{
		{ID: "upper", Kind: OutputLine}, {ID: "middle", Kind: OutputLine}, {ID: "lower", Kind: OutputLine},
	},
	Pane: PaneOverlay,
	WarmUp: func(p Params) int {
		return max(emaDescriptor.WarmUp(p), atrDescriptor.WarmUp(atrParams(p)))
	},
	// The EMA and the ATR run side by side, so the channel has settled when
	// the later of the two has.
	Settle: func(p Params) int {
		a := atrParams(p)
		return max(emaDescriptor.WarmUp(p)+emaDescriptor.Settle(p), atrDescriptor.WarmUp(a)+atrDescriptor.Settle(a)) -
			max(emaDescriptor.WarmUp(p), atrDescriptor.WarmUp(a))
	},
	Reference: Reference{TALib: "EMA, ATR", Doc: "internal/indicator/docs/keltner.md"},
	Version:   1,
}

// atrParams are the params of the channel's ATR.
func atrParams(p Params) Params { return Params{"length": p.Int("atrLength")} }

type keltner struct {
	source Source
	mult   float64
	ema    ema
	atr    atr
}

func newKeltner(p Params) Indicator {
	return &keltner{source: p.Source("source"), mult: p.Float("mult"), ema: newEMAOf(p.Int("length")), atr: newATROf(p.Int("atrLength"))}
}

func (k *keltner) WarmUp() int { return max(k.ema.length-1, k.atr.length) }

func (k *keltner) Update(b marketdata.Candle) Output {
	return k.channel(k.ema.value(k.source.price(b)), k.atr.value(b))
}

func (k *keltner) Close(b marketdata.Candle) Output {
	return k.channel(k.ema.push(k.source.price(b)), k.atr.push(b))
}

func (k *keltner) channel(middle, atr float64) Output {
	if math.IsNaN(middle) || math.IsNaN(atr) {
		return Output{nan, nan, nan, nan, nan}
	}
	// The conversion rounds the product, so no platform fuses it with the
	// addition.
	w := float64(k.mult * atr)
	return Output{middle + w, middle, middle - w, nan, nan}
}

func (k *keltner) Snapshot() State { return *k }

func (k *keltner) Restore(st State) error {
	c, ok := st.(keltner)
	if !ok || c.source != k.source || c.mult != k.mult || c.ema.length != k.ema.length || c.atr.length != k.atr.length {
		return ErrState
	}
	*k = c
	return nil
}
