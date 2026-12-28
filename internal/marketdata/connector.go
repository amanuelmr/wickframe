// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

// ErrRefused marks a source's answer that the same request will never
// succeed, such as an unknown symbol. Connectors wrap it; the core takes any
// other error as transient and retries.
var ErrRefused = errors.New("source refused the request")

// ErrRegion marks a source's refusal to serve this network's country or
// region. It wraps ErrRefused, as asking again from the same place fails too.
var ErrRegion = fmt.Errorf("%w: not available in this region", ErrRefused)

// Connector is a market data source. Connectors translate the source's protocol
// and nothing else; the core retries, validates and stores.
type Connector interface {
	Info() ConnectorInfo

	// Instruments lists the source's instruments, with their precision and
	// status. ID and Source are left for the caller to set.
	Instruments(ctx context.Context) ([]Instrument, error)

	// History returns the closed candles of one series with From <= T < To,
	// oldest first. It pages through the source as needed. The candles'
	// InstrumentID is left zero for the caller to set.
	History(ctx context.Context, req HistoryRequest) ([]Candle, error)

	// Stream sends updates for subs to sink until ctx is done or the stream
	// fails. Each set received from changes replaces subs, on the same
	// connection where the source allows it. Reconnecting is the caller's job.
	Stream(ctx context.Context, subs []StreamSub, changes <-chan []StreamSub, sink StreamSink) error
}

// HistoryRequest selects a range of one series by the source's own symbol.
type HistoryRequest struct {
	Symbol   string
	TF       Timeframe
	From, To int64 // open times, Unix ms UTC
}

// ConnectorInfo is a connector's static metadata.
type ConnectorInfo struct {
	ID, Name, Version string
	TermsURL          string // the source's API terms of use
	Auth              Auth
	Freshness         Freshness
	Coverage          string      // the part of the market the data covers, when not all of it
	NativeTimeframes  []Timeframe // available from History
	StreamTimeframes  []Timeframe // available from Stream
	Capabilities      []Capability
	Limits            Limits
	SettingsSchema    string // JSON Schema of the connector's user settings
}

// Auth is what a source needs to serve market data.
type Auth string

// Authentication modes.
const (
	AuthNone         Auth = "none"
	AuthAPIKey       Auth = "api_key"
	AuthAPIKeySecret Auth = "api_key_secret"
	AuthOAuth        Auth = "oauth"
)

// Freshness is "realtime", "eod" or "delayed(<duration>)", such as
// "delayed(15m)".
type Freshness string

// Freshness values that need no duration.
const (
	FreshnessRealtime Freshness = "realtime"
	FreshnessEOD      Freshness = "eod"
)

// Capability is an optional feature of a source.
type Capability string

// Optional source features.
const (
	CapabilityTrades           Capability = "trades"
	CapabilityOrderbook        Capability = "orderbook"
	CapabilityExtendedHours    Capability = "extended_hours"
	CapabilityCorporateActions Capability = "corporate_actions"
	CapabilityBulkHistory      Capability = "bulk_history"
	// CapabilityEveryPeriod is a source with a bar for every period, with or
	// without trades, so a period it has no bar for is an outage.
	CapabilityEveryPeriod Capability = "every_period"
)

// Limits are a source's documented budgets. Zero means no limit.
type Limits struct {
	MaxBarsPerRequest        int
	RequestWeight            int // per RequestWeightWindow, per IP
	RequestWeightWindow      time.Duration
	MaxStreamsPerConnection  int
	ConnectionAttempts       int // per ConnectionAttemptsWindow, per IP
	ConnectionAttemptsWindow time.Duration
	MaxConnectionLifetime    time.Duration
	HistoryDepth             int // bars the source keeps per series
}

// StreamSub selects one live candle series by the source's own symbol.
type StreamSub struct {
	Symbol string
	TF     Timeframe
}

// StreamSink receives a stream's updates. Calls come from one goroutine.
type StreamSink interface {
	Candle(u CandleUpdate)
}

// CandleUpdate is a forming or closed candle from a source. A closed candle
// sent again with a higher Rev is a correction.
type CandleUpdate struct {
	InstrumentID  int32 // set by the core; connectors leave it zero
	Sub           StreamSub
	T             int64 // open time, Unix ms UTC
	O, H, L, C, V float64
	Closed        bool
	Rev           int16
	// Resumed marks the first closed candle of a series since its stream
	// started or restarted; set by the core.
	Resumed bool
	// After is, on a Resumed candle, the open time of the newest closed
	// candle the series' stream delivered before it, or 0; set by the core.
	After int64
	// Session is, on a Resumed candle, the instrument's; set by the core.
	Session string
}

// Connectors are the connectors of the running sources, by slug.
type Connectors interface {
	// Connector returns the connector of a source, or nil if it is not running.
	Connector(slug string) Connector
	// Slugs returns the running sources' slugs, sorted.
	Slugs() []string
}

// ConnectorMap is a fixed set of connectors by slug.
type ConnectorMap map[string]Connector

// Connector implements Connectors.
func (m ConnectorMap) Connector(slug string) Connector { return m[slug] }

// Slugs implements Connectors.
func (m ConnectorMap) Slugs() []string { return slices.Sorted(maps.Keys(m)) }
