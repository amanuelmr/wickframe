// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"slices"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var mfiDescriptor = Descriptor{
	ID: "mfi", Name: "Money Flow Index", ShortName: "MFI",
	Category: CategoryVolume,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 14, Min: 2, Max: 500},
	},
	Outputs:   []OutputDesc{{ID: "mfi", Kind: OutputLine}},
	Pane:      PaneSeparate,
	Levels:    []float64{20, 80},
	Range:     &[2]float64{0, 100},
	WarmUp:    func(p Params) int { return p.Int("length") },
	Settle:    func(Params) int { return 0 },
	Reference: Reference{TALib: "MFI", Doc: "internal/indicator/docs/mfi.md"},
	Version:   1,
}

type mfi struct {
	length int
	n      int     // closed bars, up to length
	prev   float64 // the last closed typical price
	// The money flows of the last length closed bars after the first,
	// positive where the typical price rose and negative where it fell.
	ring     []float64
	next     int      // the ring slot of the next flow
	pos, neg neumaier // the positive and negative flows of the last length-1
}

func newMFI(p Params) Indicator {
	l := p.Int("length")
	return &mfi{length: l, ring: make([]float64, l)}
}

func (m *mfi) WarmUp() int { return m.length }

func (m *mfi) Update(b marketdata.Candle) Output {
	v, _, _ := m.step(b)
	return output(v)
}

func (m *mfi) Close(b marketdata.Candle) Output {
	v, tp, flow := m.step(b)
	if m.n > 0 {
		m.ring[m.next] = flow
		m.next = (m.next + 1) % m.length
		// The ring slot after the flow holds the one leaving the window, or 0
		// while the ring fills.
		out := m.ring[m.next]
		m.pos = m.pos.add(max(flow, 0)).add(-max(out, 0))
		m.neg = m.neg.add(max(-flow, 0)).add(-max(-out, 0))
	}
	m.prev = tp
	if m.n < m.length {
		m.n++
	}
	return output(v)
}

// step returns the MFI at b, b's typical price and its money flow. A window
// with no flow either way is the neutral 50.
func (m *mfi) step(b marketdata.Candle) (v, tp, flow float64) {
	tp = SourceHLC3.price(b)
	if m.n == 0 {
		return nan, tp, 0
	}
	switch {
	case tp > m.prev:
		flow = tp * b.V
	case tp < m.prev:
		flow = -tp * b.V
	}
	if m.n < m.length {
		return nan, tp, flow
	}
	pos, neg := m.pos.add(max(flow, 0)).value(), m.neg.add(max(-flow, 0)).value()
	if t := pos + neg; t > 0 {
		return 100 * (pos / t), tp, flow
	}
	return 50, tp, flow
}

func (m *mfi) Snapshot() State {
	c := *m
	c.ring = slices.Clone(m.ring)
	return c
}

func (m *mfi) Restore(st State) error {
	c, ok := st.(mfi)
	if !ok || c.length != m.length {
		return ErrState
	}
	ring := m.ring
	*m = c
	m.ring = ring
	copy(m.ring, c.ring)
	return nil
}
