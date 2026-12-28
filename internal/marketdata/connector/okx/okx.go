// SPDX-License-Identifier: AGPL-3.0-only

// Package okx is the OKX v5 connector (04-market-data §3). It reads public
// candles of spot pairs and linear perpetual swaps and needs no account.
package okx

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/feed"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/retry"
)

// Hosts, verified 2026-12-28.
const (
	DefaultRESTURL   = "https://openapi.okx.com"
	DefaultStreamURL = "wss://ws.okx.com:8443/ws/v5/business"
)

var limits = marketdata.Limits{
	MaxBarsPerRequest: 300,
	// /market/history-candles and /public/instruments each allow 20
	// requests in 2 s per IP.
	RequestWeight:       20,
	RequestWeightWindow: 2 * time.Second,
	// Subscribe messages are limited to 64 KB, not a number of channels.
	MaxStreamsPerConnection:  1000,
	ConnectionAttempts:       3,
	ConnectionAttemptsWindow: time.Second,
}

// bars are the candle sizes of each timeframe. Six hours and longer take the
// "utc" ones, which open at UTC midnight like every other 24x7 source; the
// plain ones open at midnight UTC+8.
var bars = map[marketdata.Timeframe]string{
	marketdata.TF1m: "1m", marketdata.TF3m: "3m", marketdata.TF5m: "5m", marketdata.TF15m: "15m",
	marketdata.TF30m: "30m", marketdata.TF1h: "1H", marketdata.TF2h: "2H", marketdata.TF4h: "4H",
	marketdata.TF6h: "6Hutc", marketdata.TF12h: "12Hutc", marketdata.TF1D: "1Dutc", marketdata.TF1W: "1Wutc",
	marketdata.TF1M: "1Mutc",
}

// Options configures a Connector. Zero fields take the defaults.
type Options struct {
	RESTURL, StreamURL string
	HTTPClient         *http.Client
	Clock              clock.Clock
	// Limiters shares rate limits with other connectors on the same hosts.
	Limiters *marketdata.HostLimiters
	// SilenceTimeout is how long a stream may go without a message before it
	// counts as dead, and PingInterval how often it pings.
	SilenceTimeout, PingInterval time.Duration
}

// Connector reads OKX candles.
type Connector struct {
	rest, stream  string
	http          *http.Client
	clk           clock.Clock
	calls         *marketdata.Limiter // REST requests per IP
	dials         *marketdata.Limiter // stream connection attempts per IP
	silence, ping time.Duration
}

var _ marketdata.Connector = (*Connector)(nil)

// New returns a Connector.
func New(o Options) *Connector {
	c := &Connector{rest: o.RESTURL, stream: o.StreamURL, http: o.HTTPClient, clk: o.Clock, silence: o.SilenceTimeout, ping: o.PingInterval}
	if c.silence == 0 {
		c.silence = silenceTimeout
	}
	if c.ping == 0 {
		c.ping = pingEvery
	}
	if c.rest == "" {
		c.rest = DefaultRESTURL
	}
	if c.stream == "" {
		c.stream = DefaultStreamURL
	}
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

// Info implements marketdata.Connector.
func (c *Connector) Info() marketdata.ConnectorInfo {
	tfs := make([]marketdata.Timeframe, 0, len(bars))
	for tf := marketdata.TF1m; tf <= marketdata.TF1M; tf++ {
		tfs = append(tfs, tf)
	}
	return marketdata.ConnectorInfo{
		ID: "okx", Name: "OKX", Version: "1.0.0",
		TermsURL:         "https://www.okx.com/help/okx-api-agreement",
		Auth:             marketdata.AuthNone,
		Freshness:        marketdata.FreshnessRealtime,
		NativeTimeframes: tfs,
		StreamTimeframes: tfs,
		Limits:           limits,
		SettingsSchema:   `{"type":"object","additionalProperties":false}`,
	}
}

const (
	maxAttempts = 5
	maxPageSize = 16 << 20
)

var limitBackoff = retry.Backoff{Base: time.Second, Max: time.Minute}

// Instruments implements marketdata.Connector: spot pairs and the swaps
// settled in their quote currency, which OKX calls linear.
func (c *Connector) Instruments(ctx context.Context) ([]marketdata.Instrument, error) {
	var out []marketdata.Instrument
	for _, kind := range []string{"SPOT", "SWAP"} {
		var list []instrumentInfo
		if err := c.get(ctx, "/api/v5/public/instruments", url.Values{"instType": {kind}}, &list); err != nil {
			return nil, fmt.Errorf("okx instruments %s: %w", kind, err)
		}
		for _, s := range list {
			if kind == "SWAP" && s.CtType != "linear" {
				continue
			}
			in, err := s.instrument()
			if err != nil {
				return nil, fmt.Errorf("okx instruments %s: %w", s.InstID, err)
			}
			out = append(out, in)
		}
	}
	return out, nil
}

type instrumentInfo struct {
	InstID   string `json:"instId"`
	InstType string `json:"instType"`
	BaseCcy  string `json:"baseCcy"` // spot
	QuoteCcy string `json:"quoteCcy"`
	Uly      string `json:"uly"` // swap: BTC-USDT
	CtType   string `json:"ctType"`
	CtVal    string `json:"ctVal"`
	TickSz   string `json:"tickSz"`
	LotSz    string `json:"lotSz"`
	State    string `json:"state"`
}

func (s instrumentInfo) instrument() (marketdata.Instrument, error) {
	in := marketdata.Instrument{
		Symbol: s.InstID, Kind: marketdata.KindCryptoSpot, Base: s.BaseCcy, Quote: s.QuoteCcy,
		Session: "24x7", Timezone: "UTC", Status: marketdata.StatusHalted,
	}
	if s.State == "live" {
		in.Status = marketdata.StatusActive
	}
	if err := parseDecimals([]string{s.TickSz, s.LotSz}, &in.TickSize, &in.LotSize); err != nil {
		return in, err
	}
	in.Display = in.Base + "/" + in.Quote
	if s.InstType != "SWAP" {
		return in, nil
	}
	base, quote, ok := strings.Cut(s.Uly, "-")
	if !ok {
		return in, fmt.Errorf("underlying %q is not BASE-QUOTE", s.Uly)
	}
	ctVal, err := feed.ParseDecimal(s.CtVal)
	if err != nil {
		return in, err //nolint:wrapcheck // feed names the value
	}
	// Swaps trade whole contracts of ctVal base units; volumes are in base
	// units too.
	in.Kind, in.Base, in.Quote, in.Display = marketdata.KindCryptoPerp, base, quote, base+"/"+quote+" perpetual"
	in.LotSize *= ctVal
	return in, nil
}

// History implements marketdata.Connector. OKX returns the newest candles
// first, so it pages back from the end of the range with after, which, like
// before, leaves out the given time.
func (c *Connector) History(ctx context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	bar, ok := bars[req.TF]
	if !ok {
		return nil, fmt.Errorf("okx history: timeframe %v is not available: %w", req.TF, marketdata.ErrRefused)
	}
	swap := strings.HasSuffix(req.Symbol, "-SWAP")
	var out []marketdata.Candle
	for after := req.To; after > req.From; {
		q := url.Values{
			"instId": {req.Symbol}, "bar": {bar}, "limit": {strconv.Itoa(limits.MaxBarsPerRequest)},
			"after": {strconv.FormatInt(after, 10)}, "before": {strconv.FormatInt(req.From-1, 10)},
		}
		var page []candle
		if err := c.get(ctx, "/api/v5/market/history-candles", q, &page); err != nil {
			return nil, fmt.Errorf("okx history %s %s: %w", req.Symbol, bar, err)
		}
		for _, k := range page {
			if k.closed && k.t >= req.From && k.t < after {
				out = append(out, k.candle(req.TF, swap))
			}
		}
		if len(page) < limits.MaxBarsPerRequest {
			break
		}
		after = page[len(page)-1].t
	}
	slices.SortFunc(out, func(a, b marketdata.Candle) int { return cmp.Compare(a.T, b.T) })
	return out, nil
}

// get sends a GET to the REST host and decodes the data of its
// {"code","msg","data"} answer into out. A rate limit pauses every request
// to the host and this one is sent again; a 403 or code 51155 is OKX refusing
// the country.
func (c *Connector) get(ctx context.Context, path string, q url.Values, out any) error {
	for attempt := 1; ; attempt++ {
		if err := c.calls.Reserve(ctx, 1); err != nil {
			return err //nolint:wrapcheck // the caller adds the request
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.rest+path+"?"+q.Encode(), nil)
		if err != nil {
			return fmt.Errorf("build request: %w", err)
		}
		res, err := c.http.Do(req)
		if err != nil {
			return fmt.Errorf("send request: %w", err)
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, maxPageSize))
		_ = res.Body.Close()
		if err != nil {
			return fmt.Errorf("read response: %w", err)
		}
		var env struct {
			Code string         `json:"code"`
			Msg  string         `json:"msg"`
			Data jsontext.Value `json:"data"`
		}
		decoded := json.Unmarshal(body, &env) == nil
		switch {
		case res.StatusCode == http.StatusForbidden || decoded && env.Code == "51155":
			return fmt.Errorf("%w: HTTP %d %s", marketdata.ErrRegion, res.StatusCode, env.Msg)
		case res.StatusCode == http.StatusTooManyRequests || decoded && env.Code == "50011":
			c.calls.Pause(limitBackoff.Delay(attempt - 1))
			if attempt == maxAttempts {
				return fmt.Errorf("rate limited %d times", attempt)
			}
			continue
		case res.StatusCode >= 500:
			return fmt.Errorf("HTTP %d: %.200q", res.StatusCode, body)
		case !decoded:
			return fmt.Errorf("HTTP %d: not JSON: %.200q", res.StatusCode, body)
		case env.Code != "0":
			// 51001 is an unknown instrument.
			return fmt.Errorf("%w: %s (code %s)", marketdata.ErrRefused, env.Msg, env.Code)
		}
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("decode data: %w", err)
		}
		return nil
	}
}

// candle is one row of OKX's candles, REST or stream: [ts, o, h, l, c, vol,
// volCcy, volCcyQuote, confirm], all strings. vol counts contracts for swaps
// and base units for spot; volCcy is base units for swaps.
type candle struct {
	t                           int64
	o, h, l, c, v, vCcy, vQuote float64
	closed                      bool
}

func (k *candle) UnmarshalJSON(b []byte) error {
	var row []string
	if err := json.Unmarshal(b, &row); err != nil {
		return err //nolint:wrapcheck // json adds the position
	}
	if len(row) < 9 {
		return fmt.Errorf("candle has %d fields, want 9", len(row))
	}
	t, err := strconv.ParseInt(row[0], 10, 64)
	if err != nil {
		return fmt.Errorf("candle ts: %w", err)
	}
	k.t, k.closed = t, row[8] == "1"
	return parseDecimals(row[1:8], &k.o, &k.h, &k.l, &k.c, &k.v, &k.vCcy, &k.vQuote)
}

func (k candle) candle(tf marketdata.Timeframe, swap bool) marketdata.Candle {
	v := k.v
	if swap {
		v = k.vCcy
	}
	qv := k.vQuote
	return marketdata.Candle{TF: tf, T: k.t, O: k.o, H: k.h, L: k.l, C: k.c, V: v, QV: &qv}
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
