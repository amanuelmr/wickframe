// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"
	"slices"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var donchianDescriptor = Descriptor{
	ID: "donchian", Name: "Donchian Channels", ShortName: "DC",
	Category: CategoryVolatility,
	Params: []Param{
		{ID: "length", Title: "Length", Kind: ParamInt, Default: 20, Min: 2, Max: 1000},
	},
	Outputs: []OutputDesc{
		{ID: "upper", Kind: OutputLine}, {ID: "middle", Kind: OutputLine}, {ID: "lower", Kind: OutputLine},
	},
	Pane:      PaneOverlay,
	WarmUp:    func(p Params) int { return p.Int("length") - 1 },
	Settle:    func(Params) int { return 0 },
	Reference: Reference{TALib: "MAX, MIN", Doc: "internal/indicator/docs/donchian.md"},
	Version:   1,
}

type donchian struct {
	length int
	n      int // closed bars
	// The highest high, and the lowest low negated, over the last length-1
	// closed bars.
	highs, lows maxWindow
}

func newDonchian(p Params) Indicator {
	l := p.Int("length")
	return &donchian{length: l, highs: newMaxWindow(l), lows: newMaxWindow(l)}
}

func (d *donchian) WarmUp() int { return d.length - 1 }

func (d *donchian) Update(b marketdata.Candle) Output { return d.value(b) }

func (d *donchian) Close(b marketdata.Candle) Output {
	out := d.value(b)
	d.highs.push(d.n, b.H)
	d.lows.push(d.n, -b.L)
	d.n++
	d.highs.evict(d.n - (d.length - 1))
	d.lows.evict(d.n - (d.length - 1))
	return out
}

func (d *donchian) value(b marketdata.Candle) Output {
	if d.n < d.length-1 {
		return Output{nan, nan, nan, nan, nan}
	}
	upper, lower := max(d.highs.max(), b.H), -max(d.lows.max(), -b.L)
	return Output{upper, (upper + lower) / 2, lower, nan, nan}
}

func (d *donchian) Snapshot() State {
	c := *d
	c.highs, c.lows = d.highs.clone(), d.lows.clone()
	return c
}

func (d *donchian) Restore(st State) error {
	c, ok := st.(donchian)
	if !ok || c.length != d.length {
		return ErrState
	}
	d.n = c.n
	d.highs.restore(c.highs)
	d.lows.restore(c.lows)
	return nil
}

// maxWindow is a monotonic deque: the values of a sliding window that may
// still become its maximum, oldest first and decreasing, so the maximum is the
// front and each value is pushed and dropped once.
type maxWindow struct {
	ids        []int     // the bar of each value, in a ring
	vals       []float64 // the values, in the same ring
	head, size int
}

func newMaxWindow(capacity int) maxWindow {
	return maxWindow{ids: make([]int, capacity), vals: make([]float64, capacity)}
}

// push adds bar id's value v, dropping the values before it that v exceeds or
// equals, which can no longer be the maximum.
func (w *maxWindow) push(id int, v float64) {
	for w.size > 0 && w.vals[w.slot(w.size-1)] <= v {
		w.size--
	}
	i := w.slot(w.size)
	w.ids[i], w.vals[i] = id, v
	w.size++
}

// evict drops the values of the bars before id.
func (w *maxWindow) evict(id int) {
	for w.size > 0 && w.ids[w.head] < id {
		w.head = (w.head + 1) % len(w.ids)
		w.size--
	}
}

// max returns the window's maximum, or -Inf if it is empty.
func (w *maxWindow) max() float64 {
	if w.size == 0 {
		return math.Inf(-1)
	}
	return w.vals[w.head]
}

func (w *maxWindow) slot(i int) int { return (w.head + i) % len(w.ids) }

func (w *maxWindow) clone() maxWindow {
	c := *w
	c.ids, c.vals = slices.Clone(w.ids), slices.Clone(w.vals)
	return c
}

func (w *maxWindow) restore(c maxWindow) {
	w.head, w.size = c.head, c.size
	copy(w.ids, c.ids)
	copy(w.vals, c.vals)
}
