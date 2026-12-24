// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import "github.com/amanuelmr/wickframe/internal/marketdata"

var sarDescriptor = Descriptor{
	ID: "sar", Name: "Parabolic SAR", ShortName: "SAR",
	Category: CategoryTrend,
	Params: []Param{
		{ID: "acceleration", Title: "Acceleration", Kind: ParamNumber, Default: 0.02, Min: 0.01, Max: 1},
		{ID: "maximum", Title: "Maximum", Kind: ParamNumber, Default: 0.2, Min: 0.01, Max: 1},
	},
	Outputs: []OutputDesc{{ID: "sar", Kind: OutputDots}},
	Pane:    PaneOverlay,
	WarmUp:  func(Params) int { return 1 },
	// SAR has no closed-form settle period: it forgets its start only at a
	// reversal. This bound is about twice the worst measured; see the formula
	// page.
	Settle:    func(Params) int { return 1100 },
	Reference: Reference{TALib: "SAR", Doc: "internal/indicator/docs/sar.md"},
	Version:   1,
}

type sar struct {
	step0, max float64 // the acceleration step and its maximum
	n          int     // closed bars, up to 2
	long       bool
	af, ep     float64 // the acceleration factor and the extreme point
	sar        float64 // the SAR of the next bar
	high, low  float64 // the last closed bar's high and low
}

// newSAR starts the acceleration at no more than its maximum, as TA-Lib does.
func newSAR(p Params) Indicator {
	return &sar{step0: min(p.Float("acceleration"), p.Float("maximum")), max: p.Float("maximum")}
}

func (s *sar) WarmUp() int { return 1 }

func (s *sar) Update(b marketdata.Candle) Output {
	v, _ := s.next(b)
	return output(v)
}

func (s *sar) Close(b marketdata.Candle) Output {
	v, next := s.next(b)
	*s = next
	return output(v)
}

// next returns the SAR at b and the state once b closes, as TA-Lib's SAR
// computes it. On the second bar it starts long unless the low fell further
// than the high rose, from the first bar's low or high.
func (s *sar) next(b marketdata.Candle) (float64, sar) {
	c, prev := *s, *s
	c.high, c.low = b.H, b.L
	switch s.n {
	case 0:
		c.n = 1
		return nan, c
	case 1:
		c.n = 2
		down, up := s.low-b.L, b.H-s.high
		c.long = !(down > 0 && up < down)
		c.af = s.step0
		if c.long {
			c.ep, c.sar = b.H, s.low
		} else {
			c.ep, c.sar = b.L, s.high
		}
		// TA-Lib takes the second bar as the one before it too.
		prev = c
	}
	v := prev.sar
	if c.long {
		if b.L <= prev.sar {
			c.long, v = false, max(prev.ep, prev.high, b.H)
			c.af, c.ep = prev.step0, b.L
			c.sar = max(v+float64(c.af*(c.ep-v)), prev.high, b.H)
			return v, c
		}
		if b.H > prev.ep {
			c.ep, c.af = b.H, min(prev.af+prev.step0, prev.max)
		}
		c.sar = min(v+float64(c.af*(c.ep-v)), prev.low, b.L)
		return v, c
	}
	if b.H >= prev.sar {
		c.long, v = true, min(prev.ep, prev.low, b.L)
		c.af, c.ep = prev.step0, b.H
		c.sar = min(v+float64(c.af*(c.ep-v)), prev.low, b.L)
		return v, c
	}
	if b.L < prev.ep {
		c.ep, c.af = b.L, min(prev.af+prev.step0, prev.max)
	}
	c.sar = max(v+float64(c.af*(c.ep-v)), prev.high, b.H)
	return v, c
}

func (s *sar) Snapshot() State { return *s }

func (s *sar) Restore(st State) error {
	c, ok := st.(sar)
	if !ok || c.step0 != s.step0 || c.max != s.max {
		return ErrState
	}
	*s = c
	return nil
}
