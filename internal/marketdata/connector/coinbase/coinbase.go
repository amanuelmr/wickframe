// SPDX-License-Identifier: AGPL-3.0-only

// Package coinbase is the Coinbase Advanced Trade connector (04-market-data
// §3). It reads public market data, which needs no account. Read on
// 2026-12-06:
//
//   - https://docs.cdp.coinbase.com/api-reference/advanced-trade-api/rest-api/public/get-public-product-candles
//   - https://docs.cdp.coinbase.com/api-reference/advanced-trade-api/rest-api/public/list-public-products
//   - https://docs.cdp.coinbase.com/coinbase-app/advanced-trade-apis/rest-api
//   - https://docs.cdp.coinbase.com/coinbase-app/advanced-trade-apis/websocket/websocket-overview
//   - https://docs.cdp.coinbase.com/coinbase-app/advanced-trade-apis/websocket/websocket-rate-limits
//   - https://docs.cdp.coinbase.com/api-reference/advanced-trade-api/websocket/market-trades
//   - https://docs.cdp.coinbase.com/api-reference/advanced-trade-api/websocket/heartbeats
//
// The docs leave out what the live endpoints show: candles come newest first,
// both ends of a range are included, the forming candle is too, and a minute
// without trades has no candle.
package coinbase

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/feed"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/retry"
)

// Default hosts.
const (
	DefaultRESTURL   = "https://api.coinbase.com"
	DefaultStreamURL = "wss://advanced-trade-ws.coinbase.com"
)

var limits = marketdata.Limits{
	MaxBarsPerRequest: 350,
	// Advanced Trade states no limit for public endpoints; this is the
	// Exchange API's public limit.
	RequestWeight:       10,
	RequestWeightWindow: time.Second,
	// Coinbase suggests spreading busy products over connections, and every
	// trade of each arrives.
	MaxStreamsPerConnection:  100,
	ConnectionAttempts:       8,
	ConnectionAttemptsWindow: time.Second,
}

// Candle granularities and their lengths in seconds.
var granularities = map[marketdata.Timeframe]struct {
	name    string
	seconds int64
}{
	marketdata.TF1m: {"ONE_MINUTE", 60}, marketdata.TF5m: {"FIVE_MINUTE", 300},
	marketdata.TF15m: {"FIFTEEN_MINUTE", 900}, marketdata.TF30m: {"THIRTY_MINUTE", 1800},
	marketdata.TF1h: {"ONE_HOUR", 3600}, marketdata.TF2h: {"TWO_HOUR", 7200},
	marketdata.TF4h: {"FOUR_HOUR", 14400}, marketdata.TF6h: {"SIX_HOUR", 21600},
	marketdata.TF1D: {"ONE_DAY", 86400},
}

// Options configures a Connector. Zero fields take the defaults.
type Options struct {
	RESTURL, StreamURL string
	HTTPClient         *http.Client // for REST requests
	Clock              clock.Clock
	// Limiters shares rate limits with other connectors on the same hosts.
	Limiters *marketdata.HostLimiters
	// SilenceTimeout is how long a stream may go without a message before it
	// counts as dead; the default is 10 s.
	SilenceTimeout time.Duration
}

// Connector reads Coinbase candles and trades.
type Connector struct {
	rest, stream string
	http         *http.Client
	clk          clock.Clock
	calls        *marketdata.Limiter // REST requests per IP
	dials        *marketdata.Limiter // stream connection attempts per IP
	silence      time.Duration
}

var _ marketdata.Connector = (*Connector)(nil)

// New returns a Connector.
func New(o Options) *Connector {
	c := &Connector{rest: o.RESTURL, stream: o.StreamURL, http: o.HTTPClient, clk: o.Clock, silence: o.SilenceTimeout}
	if c.silence == 0 {
		c.silence = silenceTimeout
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
	c.calls = hl.Get(host(c.rest)+" calls", limits.RequestWeight, limits.RequestWeightWindow)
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
	var tfs []marketdata.Timeframe
	for tf := marketdata.TF1m; tf <= marketdata.TF1M; tf++ {
		if _, ok := granularities[tf]; ok {
			tfs = append(tfs, tf)
		}
	}
	return marketdata.ConnectorInfo{
		ID: "coinbase", Name: "Coinbase", Version: "1.0.0",
		TermsURL:         "https://www.coinbase.com/legal/market_data",
		Auth:             marketdata.AuthNone,
		Freshness:        marketdata.FreshnessRealtime,
		NativeTimeframes: tfs,
		// Live bars are built from trades (see Stream).
		StreamTimeframes: []marketdata.Timeframe{marketdata.TF1m},
		Limits:           limits,
		SettingsSchema:   `{"type":"object","additionalProperties":false}`,
	}
}

const (
	maxAttempts     = 5
	maxCandlesSize  = 1 << 20
	maxProductsSize = 32 << 20
	// A Cloudflare block gives no Retry-After.
	blockPause = time.Minute
)

var limitBackoff = retry.Backoff{Base: time.Second, Max: 5 * time.Minute}

// Instruments implements marketdata.Connector. Coinbase lists delisted
// products with status delisted; one it has disabled or limited to
// cancelling, viewing or an auction is halted.
func (c *Connector) Instruments(ctx context.Context) ([]marketdata.Instrument, error) {
	body, err := c.get(ctx, "/api/v3/brokerage/market/products", url.Values{"product_type": {"SPOT"}}, maxProductsSize)
	if err != nil {
		return nil, fmt.Errorf("coinbase instruments: %w", err)
	}
	var res struct {
		Products []struct {
			ID              string `json:"product_id"`
			Base            string `json:"base_display_symbol"`
			Quote           string `json:"quote_display_symbol"`
			PriceIncrement  string `json:"price_increment"`
			BaseIncrement   string `json:"base_increment"`
			Status          string `json:"status"`
			TradingDisabled bool   `json:"trading_disabled"`
			IsDisabled      bool   `json:"is_disabled"`
			CancelOnly      bool   `json:"cancel_only"`
			ViewOnly        bool   `json:"view_only"`
			AuctionMode     bool   `json:"auction_mode"`
		} `json:"products"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, fmt.Errorf("coinbase instruments: %w", err)
	}
	out := make([]marketdata.Instrument, 0, len(res.Products))
	for _, p := range res.Products {
		in := marketdata.Instrument{
			Symbol: p.ID, Display: p.Base + "/" + p.Quote, Kind: marketdata.KindCryptoSpot, Base: p.Base, Quote: p.Quote,
			Session: "24x7", Timezone: "UTC", Status: marketdata.StatusHalted,
		}
		switch {
		case p.Status == "delisted":
			in.Status = marketdata.StatusDelisted
		case p.Status == "online" && !p.TradingDisabled && !p.IsDisabled && !p.CancelOnly && !p.ViewOnly && !p.AuctionMode:
			in.Status = marketdata.StatusActive
		}
		if in.TickSize, err = feed.ParseDecimal(p.PriceIncrement); err != nil {
			return nil, fmt.Errorf("coinbase instruments %s: %w", p.ID, err)
		}
		if in.LotSize, err = feed.ParseDecimal(p.BaseIncrement); err != nil {
			return nil, fmt.Errorf("coinbase instruments %s: %w", p.ID, err)
		}
		out = append(out, in)
	}
	return out, nil
}

// History implements marketdata.Connector. It pages backwards from To in
// windows of at most 350 bars, and leaves out the forming bar: Coinbase
// refuses a window that starts in the future.
func (c *Connector) History(ctx context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	g, ok := granularities[req.TF]
	if !ok {
		return nil, fmt.Errorf("coinbase history: timeframe %v is not available: %w", req.TF, marketdata.ErrRefused)
	}
	step := g.seconds * 1000
	from := ceil(req.From, step)
	now := c.clk.Now().UnixMilli()
	to := min(ceil(req.To, step), now-now%step)
	var windows [][2]int64 // newest first
	for end := to; end > from; {
		start := max(from, end-int64(limits.MaxBarsPerRequest)*step)
		windows = append(windows, [2]int64{start, end})
		end = start
	}
	// The windows are fetched at once, as fast as the host's limiter allows.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	pages := make([][]marketdata.Candle, len(windows))
	var wg sync.WaitGroup
	for i, w := range windows {
		wg.Go(func() {
			page, err := c.candles(ctx, req, w[0], w[1])
			if err != nil {
				cancel(fmt.Errorf("coinbase history %s %s: %w", req.Symbol, g.name, err))
			}
			pages[i] = page
		})
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return nil, err //nolint:wrapcheck // wrapped above, or the caller's own
	}
	var out []marketdata.Candle
	for _, p := range slices.Backward(pages) {
		out = append(out, p...)
	}
	return out, nil
}

// candles fetches the closed bars of req opening in [start, end), oldest
// first.
func (c *Connector) candles(ctx context.Context, req marketdata.HistoryRequest, start, end int64) ([]marketdata.Candle, error) {
	g := granularities[req.TF]
	q := url.Values{
		"granularity": {g.name},
		"start":       {strconv.FormatInt(start/1000, 10)},
		// end includes a bar opening at it; this window does not.
		"end": {strconv.FormatInt(end/1000-1, 10)},
	}
	body, err := c.get(ctx, "/api/v3/brokerage/market/products/"+url.PathEscape(req.Symbol)+"/candles", q, maxCandlesSize)
	if err != nil {
		return nil, err
	}
	var res struct {
		Candles []candle `json:"candles"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err //nolint:wrapcheck // wrapped by History
	}
	page := make([]marketdata.Candle, 0, len(res.Candles))
	for _, k := range slices.Backward(res.Candles) {
		b, err := k.candle(req.TF)
		if err != nil {
			return nil, err
		}
		if b.T >= start && b.T < end && b.T >= req.From && b.T < req.To {
			page = append(page, b)
		}
	}
	return page, nil
}

// ceil returns the first multiple of step at or after t.
func ceil(t, step int64) int64 {
	if r := t % step; r != 0 {
		return t - r + step
	}
	return t
}

// get sends a GET to the REST host. A 429 pauses every request to the host
// for its Retry-After, then this one is sent again; a 403 pauses them and
// fails.
func (c *Connector) get(ctx context.Context, path string, q url.Values, maxSize int64) ([]byte, error) {
	for attempt := 1; ; attempt++ {
		if err := c.calls.Reserve(ctx, 1); err != nil {
			return nil, err //nolint:wrapcheck // the caller adds the request
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.rest+path+"?"+q.Encode(), nil)
		if err != nil {
			return nil, fmt.Errorf("build request: %w", err)
		}
		res, err := c.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("send request: %w", err)
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, maxSize))
		_ = res.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read response: %w", err)
		}
		switch {
		case res.StatusCode == http.StatusOK:
			return body, nil
		case res.StatusCode == http.StatusTooManyRequests:
			c.calls.Pause(retryAfter(res, limitBackoff.Delay(attempt-1)))
			if attempt == maxAttempts {
				return nil, fmt.Errorf("rate limited %d times: %s", attempt, apiError(body))
			}
		case res.StatusCode == http.StatusForbidden:
			c.calls.Pause(retryAfter(res, blockPause))
			return nil, fmt.Errorf("HTTP 403: %s", apiError(body))
		case res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != http.StatusRequestTimeout:
			return nil, fmt.Errorf("%w: HTTP %d: %s", marketdata.ErrRefused, res.StatusCode, apiError(body))
		default:
			return nil, fmt.Errorf("HTTP %d: %s", res.StatusCode, apiError(body))
		}
	}
}

func retryAfter(res *http.Response, fallback time.Duration) time.Duration {
	if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	return fallback
}

// apiError returns the message of Coinbase's {"error":…,"message":…} body.
func apiError(body []byte) string {
	var e struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) != nil || e.Message == "" {
		return fmt.Sprintf("%.200q", body)
	}
	return fmt.Sprintf("%s (%s)", e.Message, e.Error)
}

// candle is one candle of the candles endpoint, with its start in seconds.
type candle struct {
	Start  string `json:"start"`
	Low    string `json:"low"`
	High   string `json:"high"`
	Open   string `json:"open"`
	Close  string `json:"close"`
	Volume string `json:"volume"`
}

func (k candle) candle(tf marketdata.Timeframe) (marketdata.Candle, error) {
	start, err := strconv.ParseInt(k.Start, 10, 64)
	if err != nil {
		return marketdata.Candle{}, fmt.Errorf("candle start: %w", err)
	}
	b := marketdata.Candle{TF: tf, T: start * 1000}
	for i, d := range []*float64{&b.O, &b.H, &b.L, &b.C, &b.V} {
		if *d, err = feed.ParseDecimal([]string{k.Open, k.High, k.Low, k.Close, k.Volume}[i]); err != nil {
			return marketdata.Candle{}, fmt.Errorf("candle at %s: %w", k.Start, err)
		}
	}
	return b, nil
}
