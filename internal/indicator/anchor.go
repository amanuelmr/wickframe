// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import "time"

// anchorParam chooses the period an anchored indicator starts over in.
func anchorParam(def, help string) Param {
	return Param{
		ID: "anchor", Title: "Anchor", Help: help, Kind: ParamChoice, Default: def,
		Choices: []string{"session", "week", "month"},
	}
}

// anchorOf returns the function that gives the open time of the anchor period
// holding a bar's open time: its UTC day, which is the session of a 24x7
// market, its week from Monday, or its month. A session-aware source will
// supply its instruments' own session opens here.
func anchorOf(p Params) func(t int64) int64 {
	anchor := p.Choice("anchor")
	return func(t int64) int64 {
		u := time.UnixMilli(t).UTC()
		y, m, d := u.Date()
		switch anchor {
		case "week":
			d -= (int(u.Weekday()) + 6) % 7
		case "month":
			d = 1
		}
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).UnixMilli()
	}
}
