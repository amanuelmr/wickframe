// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var stochDescriptor = Descriptor{
	ID: "stoch", Name: "Stochastic", ShortName: "Stoch",
	Category: CategoryMomentum,
	Params: []Param{
		{ID: "length", Title: "%K length", Kind: ParamInt, Default: 14, Min: 1, Max: 500},
		{ID: "smoothK", Title: "%K smoothing", Kind: ParamInt, Default: 1, Min: 1, Max: 100},
		{ID: "smoothD", Title: "%D smoothing", Kind: ParamInt, Default: 3, Min: 1, Max: 100},
	},
	Outputs:   []OutputDesc{{ID: "k", Kind: OutputLine}, {ID: "d", Kind: OutputLine}},
	Pane:      PaneSeparate,
	Levels:    []float64{20, 80},
	Range:     &[2]float64{0, 100},
	WarmUp:    func(p Params) int { return p.Int("length") + p.Int("smoothK") + p.Int("smoothD") - 3 },
	Settle:    func(Params) int { return 0 },
	Reference: Reference{TALib: "STOCH", Doc: "internal/indicator/docs/stoch.md"},
	Version:   1,
}

type stoch struct {
	w    extremes
	k, d sma // the %K smoothing of the raw %K, and the %D smoothing of %K
}

func newStoch(p Params) Indicator {
	return &stoch{newExtremes(p.Int("length")), newSMAOf(p.Int("smoothK")), newSMAOf(p.Int("smoothD"))}
}

func (s *stoch) WarmUp() int { return s.w.length + s.k.length + s.d.length - 3 }

func (s *stoch) Update(b marketdata.Candle) Output {
	raw := s.raw(b)
	if math.IsNaN(raw) {
		return Output{nan, nan, nan, nan, nan}
	}
	k := s.k.value(raw)
	if math.IsNaN(k) {
		return Output{nan, nan, nan, nan, nan}
	}
	return Output{k, s.d.value(k), nan, nan, nan}
}

func (s *stoch) Close(b marketdata.Candle) Output {
	raw := s.raw(b)
	s.w.push(b)
	if math.IsNaN(raw) {
		return Output{nan, nan, nan, nan, nan}
	}
	k := s.k.push(raw)
	if math.IsNaN(k) {
		return Output{nan, nan, nan, nan, nan}
	}
	return Output{k, s.d.push(k), nan, nan, nan}
}

// raw is the unsmoothed %K, in TA-Lib's order of operations, and 0 over a
// window with no range, as TA-Lib's is.
func (s *stoch) raw(b marketdata.Candle) float64 {
	hi, lo, ok := s.w.with(b)
	if !ok {
		return nan
	}
	if d := (hi - lo) / 100; d != 0 {
		return (b.C - lo) / d
	}
	return 0
}

func (s *stoch) Snapshot() State { return stoch{s.w.clone(), s.k.clone(), s.d.clone()} }

func (s *stoch) Restore(st State) error {
	c, ok := st.(stoch)
	if !ok || c.w.length != s.w.length || c.k.length != s.k.length || c.d.length != s.d.length {
		return ErrState
	}
	s.w.restore(c.w)
	s.k.restore(c.k)
	s.d.restore(c.d)
	return nil
}
