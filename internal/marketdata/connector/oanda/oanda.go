// SPDX-License-Identifier: AGPL-3.0-only

// Package oanda is the OANDA v20 connector (04-market-data §3). It reads
// midpoint candles and prices of currency pairs with a personal access token
// from a practice or live account.
package oanda

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/feed"
	"github.com/amanuelmr/wickframe/internal/marketdata/session"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/retry"
)

// Hosts, verified 2026-12-28.
const (
	PracticeRESTURL   = "https://api-fxpractice.oanda.com"
	PracticeStreamURL = "https://stream-fxpractice.oanda.com"
	LiveRESTURL       = "https://api-fxtrade.oanda.com"
	LiveStreamURL     = "https://stream-fxtrade.oanda.com"
)

var limits = marketdata.Limits{
	MaxBarsPerRequest: 5000,
	// OANDA asks for at most 100 requests a second and 2 new connections.
	RequestWeight:            100,
	RequestWeightWindow:      time.Second,
	MaxStreamsPerConnection:  200, // instruments in one pricing stream's URL
	ConnectionAttempts:       2,
	ConnectionAttemptsWindow: time.Second,
}

// granularities are the candles of each timeframe. Hours count from 17:00
// New York and days run from 17:00 to 17:00, OANDA's default alignment and
// the FX session's; weeks and months are derived from days, as OANDA's
// begin on Friday and at 17:00 of a month's first day.
var granularities = map[marketdata.Timeframe]string{
	marketdata.TF1m: "M1", marketdata.TF5m: "M5", marketdata.TF15m: "M15", marketdata.TF30m: "M30",
	marketdata.TF1h: "H1", marketdata.TF2h: "H2", marketdata.TF4h: "H4", marketdata.TF6h: "H6",
	marketdata.TF12h: "H12", marketdata.TF1D: "D",
}

// Settings are the source settings of the connector, all text.
var Settings = []marketdata.Setting{
	{ID: "token", Title: "Personal access token", Secret: true, Required: true},
	{ID: "environment", Title: "Account the token belongs to", Options: []string{"practice", "live"}},
	{ID: "account", Title: "Account ID, or empty for the token's first account"},
}

// Options configures a Connector. Zero fields take the defaults.
type Options struct {
	Token   string
	Live    bool   // a live account's hosts in place of practice ones
	Account string // the token's first account when empty
	// RESTURL and StreamURL override the hosts that Live chooses.
	RESTURL, StreamURL string
	HTTPClient         *http.Client
	Clock              clock.Clock
	// Limiters shares rate limits with other connectors on the same hosts.
	Limiters *marketdata.HostLimiters
	// SilenceTimeout is how long a stream may go without a line before it
	// counts as dead.
	SilenceTimeout time.Duration
}

// FromSettings returns the Options of a source's settings and secrets.
func FromSettings(settings, secrets map[string]string) (Options, error) {
	o := Options{Token: secrets["token"], Account: settings["account"]}
	switch settings["environment"] {
	case "", "practice":
	case "live":
		o.Live = true
	default:
		return o, fmt.Errorf("environment %q is not practice or live", settings["environment"])
	}
	return o, nil
}

// Connector reads OANDA candles and prices.
type Connector struct {
	rest, stream, token string
	http, streamHTTP    *http.Client
	clk                 clock.Clock
	calls               *marketdata.Limiter // REST requests per IP
	dials               *marketdata.Limiter // stream connections per IP
	silence             time.Duration

	mu      sync.Mutex // guards account
	account string
}

var _ marketdata.Connector = (*Connector)(nil)

// New returns a Connector.
func New(o Options) *Connector {
	c := &Connector{
		rest: o.RESTURL, stream: o.StreamURL, token: o.Token, account: o.Account,
		http: o.HTTPClient, streamHTTP: o.HTTPClient, clk: o.Clock, silence: o.SilenceTimeout,
	}
	if c.silence == 0 {
		c.silence = silenceTimeout
	}
	rest, stream := PracticeRESTURL, PracticeStreamURL
	if o.Live {
		rest, stream = LiveRESTURL, LiveStreamURL
	}
	c.rest, c.stream = cmp.Or(c.rest, rest), cmp.Or(c.stream, stream)
	if c.http == nil {
		c.http = &http.Client{Timeout: 30 * time.Second}
		// A stream's response lasts as long as the stream.
		c.streamHTTP = &http.Client{}
	}
	if c.clk == nil {
		c.clk = clock.System{}
	}
	hl := o.Limiters
	if hl == nil {
		hl = marketdata.NewHostLimiters(c.clk)
	}
	c.calls = hl.Get(host(c.rest)+" requests", limits.RequestWeight, limits.RequestWeightWindow)
	c.dials = hl.Get(host(c.stream)+" connections", limits.ConnectionAttempts, limits.ConnectionAttemptsWindow)
	return c
}

func host(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return rawURL
}

// Session names the session every instrument trades in, so that bars of an
// hour or longer are derived counting from 17:00 New York time.
func (c *Connector) Session() string { return session.FX }

// Info implements marketdata.Connector.
func (c *Connector) Info() marketdata.ConnectorInfo {
	var tfs []marketdata.Timeframe
	for tf := marketdata.TF1m; tf <= marketdata.TF1M; tf++ {
		if _, ok := granularities[tf]; ok {
			tfs = append(tfs, tf)
		}
	}
	return marketdata.ConnectorInfo{
		ID: "oanda", Name: "OANDA", Version: "1.0.0",
		TermsURL:         "https://www1.oanda.com/resources/legal/",
		Auth:             marketdata.AuthAPIKey,
		Freshness:        marketdata.FreshnessRealtime,
		NativeTimeframes: tfs,
		StreamTimeframes: []marketdata.Timeframe{marketdata.TF1m},
		Limits:           limits,
		SettingsSchema:   `{"type":"object","additionalProperties":false}`,
	}
}

const (
	maxAttempts = 5
	maxPageSize = 16 << 20
)

var limitBackoff = retry.Backoff{Base: time.Second, Max: time.Minute}

// accountID returns the configured account, or the token's first one.
func (c *Connector) accountID(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.account != "" {
		return c.account, nil
	}
	var res struct {
		Accounts []struct {
			ID string `json:"id"`
		} `json:"accounts"`
	}
	if err := c.get(ctx, "/v3/accounts", nil, &res); err != nil {
		return "", fmt.Errorf("accounts: %w", err)
	}
	if len(res.Accounts) == 0 {
		return "", fmt.Errorf("the token has no account: %w", marketdata.ErrRefused)
	}
	c.account = res.Accounts[0].ID
	return c.account, nil
}

// Instruments implements marketdata.Connector: the account's currency pairs.
// Its metals and CFDs keep other hours than the FX session.
func (c *Connector) Instruments(ctx context.Context) ([]marketdata.Instrument, error) {
	account, err := c.accountID(ctx)
	if err != nil {
		return nil, fmt.Errorf("oanda instruments: %w", err)
	}
	var res struct {
		Instruments []struct {
			Name                string `json:"name"`
			Type                string `json:"type"`
			DisplayName         string `json:"displayName"`
			DisplayPrecision    int    `json:"displayPrecision"`
			TradeUnitsPrecision int    `json:"tradeUnitsPrecision"`
		} `json:"instruments"`
	}
	if err := c.get(ctx, "/v3/accounts/"+url.PathEscape(account)+"/instruments", nil, &res); err != nil {
		return nil, fmt.Errorf("oanda instruments: %w", err)
	}
	var out []marketdata.Instrument
	for _, s := range res.Instruments {
		base, quote, ok := strings.Cut(s.Name, "_")
		if s.Type != "CURRENCY" || !ok {
			continue
		}
		out = append(out, marketdata.Instrument{
			Symbol: s.Name, Display: s.DisplayName, Kind: marketdata.KindFX, Base: base, Quote: quote,
			TickSize: math.Pow10(-s.DisplayPrecision), LotSize: math.Pow10(-s.TradeUnitsPrecision),
			Session: session.FX, Timezone: "America/New_York", Status: marketdata.StatusActive,
		})
	}
	return out, nil
}

// History implements marketdata.Connector. It pages forward from the range's
// start, count candles at a time, and labels each day by its trading date,
// which begins at 17:00 New York the day before.
func (c *Connector) History(ctx context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	g, ok := granularities[req.TF]
	if !ok {
		return nil, fmt.Errorf("oanda history: timeframe %v is not available: %w", req.TF, marketdata.ErrRefused)
	}
	from := req.From
	if req.TF == marketdata.TF1D {
		// The candle of trading date D opens at 17:00 New York on D-1.
		from -= 24 * time.Hour.Milliseconds()
	}
	q := url.Values{
		"price": {"M"}, "granularity": {g}, "count": {strconv.Itoa(limits.MaxBarsPerRequest)},
		"from": {unixTime(from)},
	}
	var out []marketdata.Candle
	for {
		var res struct {
			Candles []struct {
				Complete bool   `json:"complete"`
				Volume   int64  `json:"volume"`
				Time     string `json:"time"`
				Mid      struct {
					O string `json:"o"`
					H string `json:"h"`
					L string `json:"l"`
					C string `json:"c"`
				} `json:"mid"`
			} `json:"candles"`
		}
		if err := c.get(ctx, "/v3/instruments/"+url.PathEscape(req.Symbol)+"/candles", q, &res); err != nil {
			return nil, fmt.Errorf("oanda history %s %s: %w", req.Symbol, g, err)
		}
		last := int64(0)
		for _, k := range res.Candles {
			t, err := parseTime(k.Time)
			if err != nil {
				return nil, fmt.Errorf("oanda history %s %s: %w", req.Symbol, g, err)
			}
			last = t
			if req.TF == marketdata.TF1D {
				t = tradingDate(t)
			}
			if !k.Complete || t < req.From || t >= req.To {
				continue
			}
			b := marketdata.Candle{TF: req.TF, T: t, V: float64(k.Volume)}
			if err := parseDecimals([]string{k.Mid.O, k.Mid.H, k.Mid.L, k.Mid.C}, &b.O, &b.H, &b.L, &b.C); err != nil {
				return nil, fmt.Errorf("oanda history %s %s: %w", req.Symbol, g, err)
			}
			out = append(out, b)
		}
		if len(res.Candles) < limits.MaxBarsPerRequest || last >= req.To {
			return out, nil
		}
		q.Set("from", unixTime(last))
		q.Set("includeFirst", "false")
	}
}

var newYork = func() *time.Location {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return loc
}()

// tradingDate returns 00:00 UTC of the trading date of a day opening at t,
// 17:00 New York time.
func tradingDate(t int64) int64 {
	y, m, d := time.UnixMilli(t).In(newYork).Add(7 * time.Hour).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).UnixMilli()
}

// unixTime formats ms as the seconds OANDA takes with
// Accept-Datetime-Format: UNIX.
func unixTime(ms int64) string {
	return strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64)
}

// parseTime parses a UNIX time, such as "1767225600.000000000", to ms.
func parseTime(s string) (int64, error) {
	sec, frac, _ := strings.Cut(s, ".")
	t, err := strconv.ParseInt(sec, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("time %q: %w", s, err)
	}
	ms := int64(0)
	if frac = (frac + "000")[:3]; frac != "000" {
		if ms, err = strconv.ParseInt(frac, 10, 64); err != nil {
			return 0, fmt.Errorf("time %q: %w", s, err)
		}
	}
	return t*1000 + ms, nil
}

// get sends a GET to the REST host and decodes its JSON answer into out. A
// rate limit pauses every request to the host and this one is sent again;
// other 4xx answers, such as a bad token or an unknown instrument, are
// refused.
func (c *Connector) get(ctx context.Context, path string, q url.Values, out any) error {
	for attempt := 1; ; attempt++ {
		if err := c.calls.Reserve(ctx, 1); err != nil {
			return err //nolint:wrapcheck // the caller adds the request
		}
		res, err := c.send(ctx, c.http, c.rest+path, q)
		if err != nil {
			return err
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, maxPageSize))
		_ = res.Body.Close()
		if err != nil {
			return fmt.Errorf("read response: %w", err)
		}
		switch {
		case res.StatusCode == http.StatusTooManyRequests:
			c.calls.Pause(limitBackoff.Delay(attempt - 1))
			if attempt == maxAttempts {
				return fmt.Errorf("rate limited %d times", attempt)
			}
			continue
		case res.StatusCode >= 400:
			return c.statusError(res.StatusCode, body)
		}
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		return nil
	}
}

func (c *Connector) send(ctx context.Context, client *http.Client, u string, q url.Values) (*http.Response, error) {
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept-Datetime-Format", "UNIX")
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	return res, nil
}

// statusError is the error of a 4xx or 5xx answer with OANDA's errorMessage,
// the token replaced, as the core logs and shows errors.
func (c *Connector) statusError(status int, body []byte) error {
	if c.token != "" {
		body = bytes.ReplaceAll(body, []byte(c.token), []byte("[redacted]"))
	}
	var e struct {
		ErrorMessage string `json:"errorMessage"`
	}
	msg := fmt.Sprintf("%.200q", body)
	if json.Unmarshal(body, &e) == nil && e.ErrorMessage != "" {
		msg = e.ErrorMessage
	}
	if status >= 500 {
		return fmt.Errorf("HTTP %d: %s", status, msg)
	}
	return fmt.Errorf("%w: HTTP %d: %s", marketdata.ErrRefused, status, msg)
}

func parseDecimals(s []string, dst ...*float64) error {
	for i, d := range dst {
		v, err := feed.ParseDecimal(s[i])
		if err != nil {
			return err //nolint:wrapcheck // feed names the value
		}
		*d = v
	}
	return nil
}
