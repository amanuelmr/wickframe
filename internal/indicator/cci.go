// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"
	"slices"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var cciDescriptor = Descriptor{
	ID: "cci", Name: "Commodity Channel Index", ShortName: "CCI",
	Category: CategoryMomentum,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 20, Min: 2, Max: 500},
	},
	Outputs:   []OutputDesc{{ID: "cci", Kind: OutputLine}},
	Pane:      PaneSeparate,
	Levels:    []float64{100, -100},
	WarmUp:    func(p Params) int { return p.Int("length") - 1 },
	Settle:    func(Params) int { return 0 },
	Reference: Reference{TALib: "CCI", Doc: "internal/indicator/docs/cci.md"},
	Version:   1,
}

type cci struct {
	length int
	n      int       // closed bars, up to length-1
	ring   []float64 // the typical prices of the last length-1 closed bars
	next   int       // the ring slot of the oldest
}

func newCCI(p Params) Indicator {
	l := p.Int("length")
	return &cci{length: l, ring: make([]float64, l-1)}
}

func (c *cci) WarmUp() int { return c.length - 1 }

func (c *cci) Update(b marketdata.Candle) Output { return output(c.value(SourceHLC3.price(b))) }

func (c *cci) Close(b marketdata.Candle) Output {
	tp := SourceHLC3.price(b)
	v := c.value(tp)
	c.ring[c.next] = tp
	c.next = (c.next + 1) % len(c.ring)
	if c.n < c.length-1 {
		c.n++
	}
	return output(v)
}

// value is computed over the whole window each time, as the mean deviation
// has no running form, in TA-Lib's order of operations; it is 0 where the
// price is at the mean or the window has no deviation, as TA-Lib's is,
// including a window of equal prices, whose rounded mean can miss them.
func (c *cci) value(tp float64) float64 {
	if c.n < c.length-1 {
		return nan
	}
	sum, equal := tp, true
	for _, x := range c.ring {
		sum += x
		equal = equal && x == tp
	}
	mean := sum / float64(c.length)
	dev := math.Abs(tp - mean)
	for _, x := range c.ring {
		dev += math.Abs(x - mean)
	}
	if d := tp - mean; d != 0 && dev != 0 && !equal {
		return d / (0.015 * (dev / float64(c.length)))
	}
	return 0
}

func (c *cci) Snapshot() State {
	s := *c
	s.ring = slices.Clone(c.ring)
	return s
}

func (c *cci) Restore(st State) error {
	s, ok := st.(cci)
	if !ok || s.length != c.length {
		return ErrState
	}
	ring := c.ring
	*c = s
	c.ring = ring
	copy(c.ring, s.ring)
	return nil
}
