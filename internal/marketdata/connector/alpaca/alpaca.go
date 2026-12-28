// SPDX-License-Identifier: AGPL-3.0-only

// Package alpaca is the Alpaca US stocks connector (04-market-data §3). It
// needs the user's API key, which a free account has; the free plan has the
// IEX exchange's trades only, not the consolidated tape. Read on
// 2026-12-25:
//
//   - https://docs.alpaca.markets/reference/stockbars
//   - https://docs.alpaca.markets/docs/real-time-stock-pricing-data
//   - https://docs.alpaca.markets/docs/streaming-market-data
//   - https://docs.alpaca.markets/docs/about-market-data-api
//   - https://docs.alpaca.markets/reference/get-v2-assets
//   - https://docs.alpaca.markets/docs/paper-trading
//
// Bars of a day and longer are labelled by their trading date (package
// session), so Alpaca's New York midnight becomes that date's 00:00 UTC.
package alpaca

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/session"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/retry"
)

// Default hosts. The trading API, which lists assets, has one host for paper
// keys and one for live keys.
const (
	DefaultDataURL   = "https://data.alpaca.markets"
	DefaultStreamURL = "wss://stream.data.alpaca.markets/v2"
	PaperTradingURL  = "https://paper-api.alpaca.markets"
	LiveTradingURL   = "https://api.alpaca.markets"
)

var limits = marketdata.Limits{
	MaxBarsPerRequest: 10_000,
	// The free plan's limit; paid plans allow more.
	RequestWeight:       200,
	RequestWeightWindow: time.Minute,
	// Alpaca states no limit on connection attempts; this keeps a restart
	// loop gentle.
	ConnectionAttempts:       10,
	ConnectionAttemptsWindow: time.Minute,
}

// Timeframes of the bars endpoint. Longer intraday ones would be aligned
// to the clock rather than to the 9:30 open, and Alpaca's weeks and months
// are labelled at New York midnight, so those are derived (Session).
var timeframes = map[marketdata.Timeframe]string{
	marketdata.TF1m: "1Min", marketdata.TF5m: "5Min", marketdata.TF15m: "15Min", marketdata.TF30m: "30Min",
	marketdata.TF1D: "1Day",
}

// Options configures a Connector. Zero fields take the defaults.
type Options struct {
	Key, Secret string
	// Feed is iex, which every plan streams, or sip, all US exchanges.
	Feed string
	// Live is set for live account keys, which list assets on another host.
	Live bool
	// Extended keeps the bars of the pre- and post-market sessions.
	Extended bool

	DataURL, TradingURL, StreamURL string
	HTTPClient                     *http.Client
	Clock                          clock.Clock
	Limiters                       *marketdata.HostLimiters
	// Tick is how often a stream pings and closes days; the default is 10 s.
	Tick time.Duration
}

// Connector reads Alpaca stock bars.
type Connector struct {
	key, secret, feed  string
	cal                *session.Calendar
	sessionName        string
	data, trading, wss string
	http               *http.Client
	clk                clock.Clock
	calls, assetCalls  *marketdata.Limiter
	dials              *marketdata.Limiter
	tick               time.Duration
}

var (
	_ marketdata.Connector    = (*Connector)(nil)
	_ marketdata.ActionSource = (*Connector)(nil)
)

// New returns a Connector.
func New(o Options) *Connector {
	c := &Connector{
		key: o.Key, secret: o.Secret, feed: o.Feed, sessionName: session.USEquities,
		data: o.DataURL, trading: o.TradingURL, wss: o.StreamURL, http: o.HTTPClient, clk: o.Clock, tick: o.Tick,
	}
	if c.tick == 0 {
		c.tick = defaultTick
	}
	if o.Extended {
		c.sessionName = session.USEquitiesExtended
	}
	c.cal, _ = session.Lookup(c.sessionName)
	if c.feed == "" {
		c.feed = "iex"
	}
	if c.data == "" {
		c.data = DefaultDataURL
	}
	if c.trading == "" {
		c.trading = PaperTradingURL
		if o.Live {
			c.trading = LiveTradingURL
		}
	}
	if c.wss == "" {
		c.wss = DefaultStreamURL
	}
	c.wss += "/" + c.feed
	if c.http == nil {
		c.http = &http.Client{Timeout: 30 * time.Second}
	}
	if c.clk == nil {
		c.clk = clock.System{}
	}
	hl := o.Limiters
	if hl == nil {
		hl = marketdata.NewHostLimiters(c.clk)
	}
	c.calls = hl.Get(host(c.data)+" calls", limits.RequestWeight, limits.RequestWeightWindow)
	c.assetCalls = hl.Get(host(c.trading)+" calls", limits.RequestWeight, limits.RequestWeightWindow)
	c.dials = hl.Get(host(c.wss)+" connections", limits.ConnectionAttempts, limits.ConnectionAttemptsWindow)
	return c
}

// Settings are the source settings of the connector, all text.
var Settings = []marketdata.Setting{
	{ID: "apiKey", Title: "API key ID", Secret: true, Required: true},
	{ID: "apiSecret", Title: "API secret key", Secret: true, Required: true},
	{ID: "feed", Title: "Feed: IEX on every plan, SIP (all US exchanges) on a paid one", Options: []string{"iex", "sip"}},
	{ID: "account", Title: "Account of the key", Options: []string{"paper", "live"}},
	{ID: "extendedHours", Title: "Extended hours, 04:00 to 20:00 New York", Options: []string{"off", "on"}},
}

// FromSettings returns the Options of a source's settings and secrets.
func FromSettings(settings, secrets map[string]string) (Options, error) {
	o := Options{Key: secrets["apiKey"], Secret: secrets["apiSecret"], Feed: settings["feed"]}
	if o.Feed != "" && o.Feed != "iex" && o.Feed != "sip" {
		return o, fmt.Errorf("feed %q is not iex or sip", o.Feed)
	}
	switch settings["account"] {
	case "", "paper":
	case "live":
		o.Live = true
	default:
		return o, fmt.Errorf("account %q is not paper or live", settings["account"])
	}
	switch settings["extendedHours"] {
	case "", "off":
	case "on":
		o.Extended = true
	default:
		return o, fmt.Errorf("extendedHours %q is not on or off", settings["extendedHours"])
	}
	return o, nil
}

// redact replaces the key and secret in a source's answer, which errors quote
// and the core logs and shows.
func (c *Connector) redact(b []byte) []byte {
	for _, s := range []string{c.key, c.secret} {
		if s != "" {
			b = bytes.ReplaceAll(b, []byte(s), []byte("[redacted]"))
		}
	}
	return b
}

func host(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return rawURL
}

// Session names the session every instrument trades in, so that bars of an
// hour or longer are derived counting from 9:30 New York time.
func (c *Connector) Session() string { return c.sessionName }

// Info implements marketdata.Connector.
func (c *Connector) Info() marketdata.ConnectorInfo {
	var tfs []marketdata.Timeframe
	for tf := marketdata.TF1m; tf <= marketdata.TF1M; tf++ {
		if _, ok := timeframes[tf]; ok {
			tfs = append(tfs, tf)
		}
	}
	caps := []marketdata.Capability(nil)
	if c.sessionName == session.USEquitiesExtended {
		caps = append(caps, marketdata.CapabilityExtendedHours)
	}
	coverage := ""
	if c.feed == "iex" {
		coverage = "IEX only"
	}
	return marketdata.ConnectorInfo{
		ID: "alpaca", Name: "Alpaca", Version: "1.0.0",
		TermsURL:         "https://s3.amazonaws.com/files.alpaca.markets/disclosures/library/TermsAndConditions.pdf",
		Auth:             marketdata.AuthAPIKeySecret,
		Freshness:        marketdata.FreshnessRealtime,
		Coverage:         coverage,
		NativeTimeframes: tfs,
		StreamTimeframes: []marketdata.Timeframe{marketdata.TF1m, marketdata.TF1D},
		Capabilities:     caps,
		Limits:           limits,
		SettingsSchema:   `{"type":"object","additionalProperties":false}`,
	}
}

const (
	maxAttempts  = 5
	maxBarsSize  = 8 << 20
	maxAssetSize = 32 << 20
)

var limitBackoff = retry.Backoff{Base: time.Second, Max: time.Minute}

// Instruments implements marketdata.Connector. Alpaca marks no asset as an
// ETF, so every one is an equity; OTC assets are left out, as IEX does not
// trade them.
func (c *Connector) Instruments(ctx context.Context) ([]marketdata.Instrument, error) {
	q := url.Values{"status": {"active"}, "asset_class": {"us_equity"}}
	body, err := c.get(ctx, c.assetCalls, c.trading+"/v2/assets", q, maxAssetSize)
	if err != nil {
		return nil, fmt.Errorf("alpaca instruments: %w", err)
	}
	var assets []struct {
		Symbol   string `json:"symbol"`
		Exchange string `json:"exchange"`
		Status   string `json:"status"`
		Tradable bool   `json:"tradable"`
	}
	if err := json.Unmarshal(body, &assets); err != nil {
		return nil, fmt.Errorf("alpaca instruments: %w", err)
	}
	out := make([]marketdata.Instrument, 0, len(assets))
	for _, a := range assets {
		if a.Status != "active" || !a.Tradable || a.Exchange == "OTC" {
			continue
		}
		out = append(out, marketdata.Instrument{
			Symbol: a.Symbol, Display: a.Symbol, Kind: marketdata.KindEquity, Base: a.Symbol, Quote: "USD",
			// Prices of a dollar and more tick in cents (SEC Rule 612).
			TickSize: 0.01, LotSize: 1,
			Session: c.sessionName, Timezone: "America/New_York", Status: marketdata.StatusActive,
		})
	}
	return out, nil
}

// History implements marketdata.Connector.
func (c *Connector) History(ctx context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	tf, ok := timeframes[req.TF]
	if !ok {
		return nil, fmt.Errorf("alpaca history: timeframe %v is not available: %w", req.TF, marketdata.ErrRefused)
	}
	if req.From >= req.To {
		return nil, nil
	}
	q := url.Values{
		"symbols": {req.Symbol}, "timeframe": {tf}, "feed": {c.feed}, "adjustment": {"raw"}, "sort": {"asc"},
		"limit": {strconv.Itoa(limits.MaxBarsPerRequest)},
		// Both ends are inclusive, and no bar opening before To opens later
		// than a second before it.
		"start": {time.UnixMilli(req.From).UTC().Format(time.RFC3339)},
		"end":   {time.UnixMilli(req.To - 1000).UTC().Format(time.RFC3339)},
	}
	now := c.clk.Now()
	var out []marketdata.Candle
	for {
		body, err := c.get(ctx, c.calls, c.data+"/v2/stocks/bars", q, maxBarsSize)
		if err != nil {
			return nil, fmt.Errorf("alpaca history %s %s: %w", req.Symbol, tf, err)
		}
		var page struct {
			Bars          map[string][]bar `json:"bars"`
			NextPageToken *string          `json:"next_page_token"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("alpaca history %s %s: %w", req.Symbol, tf, err)
		}
		for _, b := range page.Bars[req.Symbol] {
			t, closed := c.label(b.T, req.TF, now)
			if !closed || t < req.From || t >= req.To {
				continue
			}
			n := b.N
			out = append(out, marketdata.Candle{TF: req.TF, T: t, O: b.O, H: b.H, L: b.L, C: b.C, V: b.V, N: &n})
		}
		if page.NextPageToken == nil || *page.NextPageToken == "" {
			return out, nil
		}
		q.Set("page_token", *page.NextPageToken)
	}
}

// actionsFrom is the first ex-date asked for.
const actionsFrom = "1990-01-01"

// maxActionsSize caps a page of corporate actions.
const maxActionsSize = 4 << 20

// CorporateActions implements marketdata.ActionSource with the splits and
// cash dividends of Alpaca's corporate actions, those announced included.
func (c *Connector) CorporateActions(ctx context.Context, symbol string) ([]marketdata.CorporateAction, error) {
	q := url.Values{
		"symbols": {symbol}, "types": {"forward_split,reverse_split,cash_dividend"}, "sort": {"asc"}, "limit": {"1000"},
		"start": {actionsFrom}, "end": {c.clk.Now().AddDate(1, 0, 0).UTC().Format(time.DateOnly)},
	}
	type split struct {
		ExDate  string  `json:"ex_date"`
		NewRate float64 `json:"new_rate"`
		OldRate float64 `json:"old_rate"`
	}
	var out []marketdata.CorporateAction
	for {
		body, err := c.get(ctx, c.calls, c.data+"/v1/corporate-actions", q, maxActionsSize)
		if err != nil {
			return nil, fmt.Errorf("alpaca corporate actions %s: %w", symbol, err)
		}
		var page struct {
			CorporateActions struct {
				ForwardSplits []split `json:"forward_splits"`
				ReverseSplits []split `json:"reverse_splits"`
				CashDividends []struct {
					ExDate string  `json:"ex_date"`
					Rate   float64 `json:"rate"`
				} `json:"cash_dividends"`
			} `json:"corporate_actions"`
			NextPageToken *string `json:"next_page_token"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("alpaca corporate actions %s: %w", symbol, err)
		}
		ca := page.CorporateActions
		for _, sp := range slices.Concat(ca.ForwardSplits, ca.ReverseSplits) {
			if sp.OldRate > 0 {
				out = append(out, marketdata.CorporateAction{ExDate: sp.ExDate, Kind: marketdata.Split, Value: sp.NewRate / sp.OldRate})
			}
		}
		for _, d := range ca.CashDividends {
			out = append(out, marketdata.CorporateAction{ExDate: d.ExDate, Kind: marketdata.Dividend, Value: d.Rate})
		}
		if page.NextPageToken == nil || *page.NextPageToken == "" {
			break
		}
		q.Set("page_token", *page.NextPageToken)
	}
	// One without an ex-date or with a zero rate cannot adjust anything.
	return slices.DeleteFunc(out, func(a marketdata.CorporateAction) bool { return a.Check() != nil }), nil
}

// label returns the open time of an Alpaca bar opening at t, with a daily
// bar's being its trading date, and whether it is a closed bar of the
// connector's session at now.
func (c *Connector) label(t time.Time, tf marketdata.Timeframe, now time.Time) (int64, bool) {
	if d, ok := marketdata.BarLength(tf); ok {
		return t.UnixMilli(), c.cal.Open(t) && !t.Add(d).After(now)
	}
	y, m, day := t.In(c.cal.Zone).Date()
	h, ok := c.cal.Day(y, m, day)
	return time.Date(y, m, day, 0, 0, 0, 0, time.UTC).UnixMilli(), ok && closeOf(h).Before(now)
}

// closeOf is when a day's bar counts as closed: a minute after its session,
// once its last minute bar is in.
func closeOf(h session.Hours) time.Time { return h.Close.Add(time.Minute) }

// get sends an authenticated GET. A 429 pauses every request to the host
// until Alpaca's limit resets, then this one is sent again.
func (c *Connector) get(ctx context.Context, calls *marketdata.Limiter, rawURL string, q url.Values, maxSize int64) ([]byte, error) {
	for attempt := 1; ; attempt++ {
		if err := calls.Reserve(ctx, 1); err != nil {
			return nil, err //nolint:wrapcheck // the caller adds the request
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL+"?"+q.Encode(), nil)
		if err != nil {
			return nil, fmt.Errorf("build request: %w", err)
		}
		req.Header.Set("APCA-API-KEY-ID", c.key)
		req.Header.Set("APCA-API-SECRET-KEY", c.secret)
		res, err := c.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("send request: %w", err)
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, maxSize))
		_ = res.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read response: %w", err)
		}
		if res.StatusCode != http.StatusOK {
			body = c.redact(body)
		}
		switch {
		case res.StatusCode == http.StatusOK:
			return body, nil
		case res.StatusCode == http.StatusTooManyRequests:
			calls.Pause(c.retryAfter(res, limitBackoff.Delay(attempt-1)))
			if attempt == maxAttempts {
				return nil, fmt.Errorf("rate limited %d times: HTTP 429", attempt)
			}
		case res.StatusCode == http.StatusUnauthorized:
			return nil, fmt.Errorf("%w: Alpaca refused the API key: HTTP 401", marketdata.ErrRefused)
		case res.StatusCode == http.StatusForbidden:
			return nil, fmt.Errorf("%w: the Alpaca plan does not cover this, as SIP data on the free plan: HTTP 403: %.200q", marketdata.ErrRefused, body)
		case res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != http.StatusRequestTimeout:
			return nil, fmt.Errorf("%w: HTTP %d: %.200q", marketdata.ErrRefused, res.StatusCode, body)
		default:
			return nil, fmt.Errorf("HTTP %d: %.200q", res.StatusCode, body)
		}
	}
}

// retryAfter reads Retry-After, else X-RateLimit-Reset, the Unix second the
// window ends.
func (c *Connector) retryAfter(res *http.Response, fallback time.Duration) time.Duration {
	if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	if s, err := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		if d := time.Unix(s, 0).Sub(c.clk.Now()); d > 0 && d <= time.Minute {
			return d
		}
	}
	return fallback
}

// bar is a bar of the bars endpoint and of the stream.
type bar struct {
	T time.Time `json:"t"`
	O float64   `json:"o"`
	H float64   `json:"h"`
	L float64   `json:"l"`
	C float64   `json:"c"`
	V float64   `json:"v"`
	N int32     `json:"n"`
}
