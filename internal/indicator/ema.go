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

type emaIndicator struct {
	source Source
	ema    ema
}

func newEMA(p Params) Indicator {
	return &emaIndicator{source: p.Source("source"), ema: newEMAOf(p.Int("length"))}
}

func (e *emaIndicator) WarmUp() int { return e.ema.length - 1 }

func (e *emaIndicator) Update(b marketdata.Candle) Output {
	return output(e.ema.value(e.source.price(b)))
}

func (e *emaIndicator) Close(b marketdata.Candle) Output {
	return output(e.ema.push(e.source.price(b)))
}

func (e *emaIndicator) Snapshot() State { return *e }

func (e *emaIndicator) Restore(st State) error {
	c, ok := st.(emaIndicator)
	if !ok || c.ema.length != e.ema.length || c.source != e.source {
		return ErrState
	}
	*e = c
	return nil
}

// ema is an exponential moving average of a series of values.
type ema struct {
	length  int
	k, beta float64 // the weights of the value and of the previous EMA
	n       int     // closed values, up to length
	sum     float64 // the sum of the closed values, until the seed
	ema     float64
}

func newEMAOf(length int) ema {
	// As TA-Lib computes them, so that k + beta is exactly 1.
	beta := float64(length-1) / float64(length+1)
	k := 1 - beta
	if beta < 0.5 {
		beta = 1 - k
	}
	return ema{length: length, k: k, beta: beta}
}

// push commits x and returns its EMA.
func (e *ema) push(x float64) float64 {
	v := e.value(x)
	if e.n < e.length-1 {
		e.sum += x
	} else {
		e.ema = v
	}
	if e.n < e.length {
		e.n++
	}
	return v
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
