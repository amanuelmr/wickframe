// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"math"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

var vwapDescriptor = Descriptor{
	ID: "vwap", Name: "Volume Weighted Average Price", ShortName: "VWAP",
	Category: CategoryVolume,
	Params: []Param{
		anchorParam("session", "Where the average starts over. A session is a UTC day for a 24x7 market, so on a daily or longer chart each bar is its own session."),
		{ID: "source", Title: "Source", Kind: ParamSource, Default: SourceHLC3},
	},
	Outputs:   []OutputDesc{{ID: "vwap", Kind: OutputLine}},
	Pane:      PaneOverlay,
	WarmUp:    func(Params) int { return 0 },
	Settle:    func(Params) int { return 0 },
	Anchor:    anchorOf,
	Reference: Reference{TALib: "VWAP", Doc: "internal/indicator/docs/vwap.md"},
	Version:   1,
}

type vwap struct {
	source Source
	anchor string
	start  func(int64) int64
	period int64    // the open of the anchor period of the last closed bar
	pv, v  neumaier // the sums of price times volume, and of volume, over the period
}

func newVWAP(p Params) Indicator {
	return &vwap{source: p.Source("source"), anchor: p.Choice("anchor"), start: anchorOf(p), period: math.MinInt64}
}

func (w *vwap) WarmUp() int { return 0 }

func (w *vwap) Update(b marketdata.Candle) Output {
	v, _, _, _ := w.step(b)
	return output(v)
}

func (w *vwap) Close(b marketdata.Candle) Output {
	v, period, pv, vol := w.step(b)
	w.period, w.pv, w.v = period, pv, vol
	return output(v)
}

// step returns the VWAP at b and what the period and sums become if b closes.
func (w *vwap) step(b marketdata.Candle) (v float64, period int64, pv, vol neumaier) {
	period, pv, vol = w.start(b.T), w.pv, w.v
	if period != w.period {
		pv, vol = neumaier{}, neumaier{}
	}
	pv, vol = pv.add(w.source.Price(b)*b.V), vol.add(b.V)
	if vol.value() == 0 {
		return nan, period, pv, vol
	}
	return pv.value() / vol.value(), period, pv, vol
}

func (w *vwap) Snapshot() State { return *w }

func (w *vwap) Restore(st State) error {
	c, ok := st.(vwap)
	if !ok || c.source != w.source || c.anchor != w.anchor {
		return ErrState
	}
	*w = c
	return nil
}
