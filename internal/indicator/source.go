// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import "github.com/amanuelmr/wickframe/internal/marketdata"

// Source is the price of a bar an indicator reads.
type Source string

// The prices an indicator can read: the bar's own, or an average of them.
const (
	SourceClose Source = "close"
	SourceOpen  Source = "open"
	SourceHigh  Source = "high"
	SourceLow   Source = "low"
	SourceHL2   Source = "hl2"
	SourceHLC3  Source = "hlc3"
	SourceOHLC4 Source = "ohlc4"
)

// Sources lists every Source, close first.
var Sources = []Source{SourceClose, SourceOpen, SourceHigh, SourceLow, SourceHL2, SourceHLC3, SourceOHLC4}

// price returns b's price for s. The averages add in TA-Lib's order
// (MEDPRICE, TYPPRICE, AVGPRICE), so they match it to the last bit.
func (s Source) price(b marketdata.Candle) float64 {
	switch s {
	case SourceClose:
		return b.C
	case SourceOpen:
		return b.O
	case SourceHigh:
		return b.H
	case SourceLow:
		return b.L
	case SourceHL2:
		return (b.H + b.L) / 2
	case SourceHLC3:
		return (b.H + b.L + b.C) / 3
	case SourceOHLC4:
		return (b.H + b.L + b.C + b.O) / 4
	}
	panic("indicator: unknown source " + string(s))
}
