// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var emaDescriptor = Descriptor{
	ID: "ema", Name: "Exponential Moving Average", ShortName: "EMA",
	Category: CategoryMovingAverage,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 9, Min: 1, Max: 1000},
		{ID: "source", Title: "Source", Kind: ParamSource, Default: SourceClose},
	},
	Outputs:   []OutputDesc{{ID: "ema", Kind: OutputLine}},
	Pane:      PaneOverlay,
	WarmUp:    func(p Params) int { return p.Int("length") - 1 },
	Settle:    func(p Params) int { return settle(2 / float64(p.Int("length")+1)) },
	Reference: Reference{TALib: "EMA", Doc: "internal/indicator/docs/ema.md"},
	Version:   1,
}

type ema struct {
	length  int
	source  Source
	k, beta float64 // the weights of the price and of the previous EMA
	n       int     // closed bars, up to length
	sum     float64 // the sum of the closed prices, until the seed
	ema     float64
}

func newEMA(p Params) Indicator {
	l := p.Int("length")
	// As TA-Lib computes them, so that k + beta is exactly 1.
	beta := float64(l-1) / float64(l+1)
	k := 1 - beta
	if beta < 0.5 {
		beta = 1 - k
	}
	return &ema{length: l, source: p.Source("source"), k: k, beta: beta}
}

func (e *ema) WarmUp() int { return e.length - 1 }

func (e *ema) Update(b marketdata.Candle) Output {
	return output(e.value(e.source.price(b)))
}

func (e *ema) Close(b marketdata.Candle) Output {
	x := e.source.price(b)
	v := e.value(x)
	if e.n < e.length-1 {
		e.sum += x
	} else {
		e.ema = v
	}
	if e.n < e.length {
		e.n++
	}
	return output(v)
}

func (e *ema) value(x float64) float64 {
	switch {
	case e.n < e.length-1:
		return nan
	case e.n == e.length-1:
		return (e.sum + x) / float64(e.length)
	}
	// An explicit fused multiply-add is exact on every platform, unlike one
	// the compiler fuses on some.
	return math.FMA(e.beta, e.ema, e.k*x)
}

func (e *ema) Snapshot() State { return *e }

func (e *ema) Restore(st State) error {
	c, ok := st.(ema)
	if !ok || c.length != e.length || c.source != e.source {
		return ErrState
	}
	*e = c
	return nil
}
