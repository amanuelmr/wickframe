// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var macdDescriptor = Descriptor{
	ID: "macd", Name: "Moving Average Convergence Divergence", ShortName: "MACD",
	Category: CategoryMomentum,
	Params: []Param{
		{ID: "fast", Title: "Fast length", Kind: ParamInt, Default: 12, Min: 1, Max: 500},
		{ID: "slow", Title: "Slow length", Kind: ParamInt, Default: 26, Min: 1, Max: 500},
		{ID: "signal", Title: "Signal length", Kind: ParamInt, Default: 9, Min: 1, Max: 500},
		{ID: "source", Title: "Source", Kind: ParamSource, Default: SourceClose},
	},
	Outputs: []OutputDesc{
		{ID: "macd", Kind: OutputLine}, {ID: "signal", Kind: OutputLine}, {ID: "histogram", Kind: OutputHistogram},
	},
	Pane:   PaneSeparate,
	WarmUp: func(p Params) int { return max(p.Int("fast"), p.Int("slow")) + p.Int("signal") - 2 },
	// The MACD line settles when the later of its EMAs does, and the signal
	// line, which smooths it, after its own settle period.
	Settle: func(p Params) int {
		f, s, g := p.Int("fast"), p.Int("slow"), p.Int("signal")
		line := max(f-1+settle(2/float64(f+1)), s-1+settle(2/float64(s+1)))
		return max(line+settle(2/float64(g+1))-(max(f, s)+g-2), 0)
	},
	Reference: Reference{TALib: "EMA", Doc: "internal/indicator/docs/macd.md"},
	Version:   1,
}

type macd struct {
	source             Source
	fast, slow, signal ema
}

func newMACD(p Params) Indicator {
	return &macd{p.Source("source"), newEMAOf(p.Int("fast")), newEMAOf(p.Int("slow")), newEMAOf(p.Int("signal"))}
}

func (m *macd) WarmUp() int { return max(m.fast.length, m.slow.length) + m.signal.length - 2 }

func (m *macd) Update(b marketdata.Candle) Output {
	x := m.source.price(b)
	line := m.fast.value(x) - m.slow.value(x)
	if math.IsNaN(line) {
		return Output{nan, nan, nan, nan, nan}
	}
	s := m.signal.value(line)
	return Output{line, s, line - s, nan, nan}
}

func (m *macd) Close(b marketdata.Candle) Output {
	x := m.source.price(b)
	line := m.fast.push(x) - m.slow.push(x)
	// The signal line starts with the first MACD value, not before it.
	if math.IsNaN(line) {
		return Output{nan, nan, nan, nan, nan}
	}
	s := m.signal.push(line)
	return Output{line, s, line - s, nan, nan}
}

func (m *macd) Snapshot() State { return *m }

func (m *macd) Restore(st State) error {
	c, ok := st.(macd)
	if !ok || c.source != m.source || c.fast.length != m.fast.length || c.slow.length != m.slow.length || c.signal.length != m.signal.length {
		return ErrState
	}
	*m = c
	return nil
}
