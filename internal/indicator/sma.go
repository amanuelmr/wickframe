// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"
	"slices"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var smaDescriptor = Descriptor{
	ID: "sma", Name: "Simple Moving Average", ShortName: "SMA",
	Category: CategoryMovingAverage,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 9, Min: 1, Max: 1000},
		{ID: "source", Title: "Source", Kind: ParamSource, Default: SourceClose},
	},
	Outputs:   []OutputDesc{{ID: "sma", Kind: OutputLine}},
	Pane:      PaneOverlay,
	WarmUp:    func(p Params) int { return p.Int("length") - 1 },
	Settle:    func(Params) int { return 0 },
	Reference: Reference{TALib: "SMA", Doc: "internal/indicator/docs/sma.md"},
	Version:   1,
}

type sma struct {
	length int
	source Source
	ring   []float64 // the last length closed prices
	next   int       // the ring slot of the next closed price
	n      int       // closed bars, up to length-1
	total  neumaier  // the sum of the last length-1 closed prices
}

func newSMA(p Params) Indicator {
	s := newSMAOf(p.Int("length"))
	s.source = p.Source("source")
	return &s
}

func newSMAOf(length int) sma { return sma{length: length, ring: make([]float64, length)} }

func (s *sma) WarmUp() int { return s.length - 1 }

func (s *sma) Update(b marketdata.Candle) Output {
	return output(s.value(s.source.price(b)))
}

func (s *sma) Close(b marketdata.Candle) Output { return output(s.push(s.source.price(b))) }

// push commits x and returns the average with it.
func (s *sma) push(x float64) float64 {
	v := s.value(x)
	s.ring[s.next] = x
	s.next = (s.next + 1) % s.length
	// The ring slot after x holds the price leaving the window, or 0 while
	// the ring fills.
	s.total = s.total.add(x).add(-s.ring[s.next])
	if s.n < s.length-1 {
		s.n++
	}
	return v
}

func (s *sma) value(x float64) float64 {
	if s.n < s.length-1 {
		return nan
	}
	return s.total.add(x).value() / float64(s.length)
}

func (s *sma) Snapshot() State { return s.clone() }

func (s *sma) Restore(st State) error {
	c, ok := st.(sma)
	if !ok || c.length != s.length || c.source != s.source {
		return ErrState
	}
	s.restore(c)
	return nil
}

func (s *sma) clone() sma {
	c := *s
	c.ring = slices.Clone(s.ring)
	return c
}

// restore copies c into s, keeping s's ring.
func (s *sma) restore(c sma) {
	ring := s.ring
	*s = c
	s.ring = ring
	copy(s.ring, c.ring)
}

// neumaier is a compensated sum: c holds the low-order bits that s lost, so
// values added and later subtracted leave no error behind.
type neumaier struct{ s, c float64 }

func (k neumaier) add(x float64) neumaier {
	t := k.s + x
	if math.Abs(k.s) >= math.Abs(x) {
		k.c += k.s - t + x
	} else {
		k.c += x - t + k.s
	}
	k.s = t
	return k
}

func (k neumaier) value() float64 { return k.s + k.c }
