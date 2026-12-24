// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var obvDescriptor = Descriptor{
	ID: "obv", Name: "On Balance Volume (anchored)", ShortName: "OBV",
	Category: CategoryVolume,
	Params: []Param{
		anchorParam("week", "OBV starts over from 0 at each anchor, unlike the usual OBV that runs from the first bar of history. Wickframe computes each range of a chart on its own, so a total from the first bar would jump where ranges meet. Choose a period longer than the chart's bars, or every bar is 0."),
	},
	Outputs:   []OutputDesc{{ID: "obv", Kind: OutputLine}},
	Pane:      PaneSeparate,
	WarmUp:    func(Params) int { return 0 },
	Settle:    func(Params) int { return 0 },
	Anchor:    anchorOf,
	Reference: Reference{TALib: "OBV", Doc: "internal/indicator/docs/obv.md"},
	Version:   1,
}

type obv struct {
	anchor string
	start  func(int64) int64
	period int64   // the open of the anchor period of the last closed bar
	prev   float64 // the last close
	obv    float64
}

func newOBV(p Params) Indicator {
	return &obv{anchor: p.Choice("anchor"), start: anchorOf(p), period: math.MinInt64}
}

func (o *obv) WarmUp() int { return 0 }

func (o *obv) Update(b marketdata.Candle) Output {
	v, _ := o.step(b)
	return output(v)
}

func (o *obv) Close(b marketdata.Candle) Output {
	v, period := o.step(b)
	o.period, o.prev, o.obv = period, b.C, v
	return output(v)
}

// step returns the OBV at b and the open of b's anchor period.
func (o *obv) step(b marketdata.Candle) (float64, int64) {
	period := o.start(b.T)
	switch {
	case period != o.period:
		return 0, period
	case b.C > o.prev:
		return o.obv + b.V, period
	case b.C < o.prev:
		return o.obv - b.V, period
	}
	return o.obv, period
}

func (o *obv) Snapshot() State { return *o }

func (o *obv) Restore(st State) error {
	c, ok := st.(obv)
	if !ok || c.anchor != o.anchor {
		return ErrState
	}
	*o = c
	return nil
}
