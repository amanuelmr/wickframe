// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"errors"
	"strings"
)

// ErrNotFound is returned for an instrument the catalogue does not hold.
var ErrNotFound = errors.New("not found")

// Instrument is a tradable symbol on one source.
type Instrument struct {
	ID       int32  // assigned by the store
	Source   string // the source's slug, such as "binance"
	Symbol   string // the source's own symbol, such as "BTCUSDT"
	Display  string // such as "BTC/USDT"
	Kind     InstrumentKind
	Base     string
	Quote    string
	TickSize float64 // minimum price increment
	LotSize  float64 // minimum quantity increment
	Session  string  // "24x7" or a session spec reference
	Timezone string  // IANA name
	Status   InstrumentStatus
}

// Key returns the instrument's key, such as "binance:BTCUSDT".
func (i Instrument) Key() string { return i.Source + ":" + i.Symbol }

// ParseInstrumentKey splits a key such as "binance:BTCUSDT" into its source
// slug and symbol.
func ParseInstrumentKey(key string) (source, symbol string, ok bool) {
	source, symbol, ok = strings.Cut(key, ":")
	return source, symbol, ok && source != "" && symbol != ""
}

// InstrumentKind is what an instrument trades.
type InstrumentKind string

// Instrument kinds.
const (
	KindCryptoSpot InstrumentKind = "crypto_spot"
	KindCryptoPerp InstrumentKind = "crypto_perp"
	KindEquity     InstrumentKind = "equity"
	KindETF        InstrumentKind = "etf"
	KindFX         InstrumentKind = "fx"
	KindIndex      InstrumentKind = "index"
)

// InstrumentStatus is whether an instrument trades.
type InstrumentStatus string

// Instrument statuses. Only active instruments are streamed.
const (
	StatusActive   InstrumentStatus = "active"
	StatusHalted   InstrumentStatus = "halted"
	StatusDelisted InstrumentStatus = "delisted"
)

// InstrumentQuery selects instruments for a search, ordered by Rank and then
// by key.
type InstrumentQuery struct {
	Text   string // a case-insensitive prefix of the symbol or display name
	Source string
	Kind   InstrumentKind
	// After and AfterRank are the key and rank of the last result already
	// returned; results start after it. An empty After starts at the top.
	After     string
	AfterRank int
	Limit     int
}

// Rank orders search results: 0 for the symbol the text spells exactly, then
// 1 for active, 2 for halted and 3 for delisted instruments.
func (q InstrumentQuery) Rank(in Instrument) int {
	switch {
	case q.Text != "" && strings.EqualFold(in.Symbol, q.Text):
		return 0
	case in.Status == StatusActive:
		return 1
	case in.Status == StatusHalted:
		return 2
	default:
		return 3
	}
}

// InstrumentRepository stores the instrument catalogue.
type InstrumentRepository interface {
	// UpsertInstruments inserts instruments or updates them by source and
	// symbol, keeping their IDs.
	UpsertInstruments(ctx context.Context, instruments []Instrument) error
	// Instrument returns the instrument with a source and symbol, or
	// ErrNotFound.
	Instrument(ctx context.Context, source, symbol string) (Instrument, error)
	// SourceInstruments returns every instrument of a source, ordered by symbol.
	SourceInstruments(ctx context.Context, source string) ([]Instrument, error)
	SearchInstruments(ctx context.Context, q InstrumentQuery) ([]Instrument, error)
}

// Range is the open times From <= T < To.
type Range struct {
	From, To int64
}

// CoverageRepository records which ranges of a series the store holds in
// full, including periods in which the source had no bars.
type CoverageRepository interface {
	// Coverage returns the covered ranges that overlap r, oldest first.
	Coverage(ctx context.Context, s Series, r Range) ([]Range, error)
	// AddCoverage records r as covered, merging it with ranges it overlaps or
	// touches.
	AddCoverage(ctx context.Context, s Series, r Range) error
}
