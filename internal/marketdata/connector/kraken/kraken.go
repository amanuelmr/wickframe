// SPDX-License-Identifier: AGPL-3.0-only

// Package kraken is the Kraken spot connector (04-market-data §3). It reads
// public market data, which needs no account. Read on 2026-12-06:
//
//   - https://docs.kraken.com/api/docs/rest-api/get-ohlc-data
//   - https://docs.kraken.com/api/docs/rest-api/get-tradable-asset-pairs
//   - https://docs.kraken.com/api/docs/guides/spot-errors
//   - https://docs.kraken.com/api/docs/guides/spot-rest-ratelimits
//   - https://docs.kraken.com/exchange/guides/rest/introduction
//   - https://docs.kraken.com/api/docs/websocket-v2/ohlc
//   - https://docs.kraken.com/api/docs/websocket-v2/heartbeat
//   - https://docs.kraken.com/exchange/guides/websockets/introduction
//
// Kraken's Global Terms (https://www.kraken.com/legal/global-terms, last
// updated 2026-12-02) say in §9 that users will not "develop any third-party
// applications that interact with Our Content without our prior written
// consent", so the source is off unless the user turns it on.
package kraken

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/feed"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/retry"
)

// Default hosts.
const (
	DefaultRESTURL   = "https://api.kraken.com"
	DefaultStreamURL = "wss://ws.kraken.com/v2"
)

var limits = marketdata.Limits{
	MaxBarsPerRequest: 720,
	// Kraken does not state a limit for public calls, so this keeps to one
	// a second, under the slowest tier's counter.
	RequestWeight:       1,
	RequestWeightWindow: time.Second,
	// Cloudflare allows about 150 connection attempts per IP in a rolling
	// 10 minutes, then bans the IP for 10 minutes.
	ConnectionAttempts:       150,
	ConnectionAttemptsWindow: 10 * time.Minute,
	// OHLC returns the newest 720 closed bars and the forming one.
	HistoryDepth: 720,
}

// Interval minutes of OHLC and the ohlc channel. Kraken's weekly bars open
// on Thursdays, not Mondays, and its 21600 is 15 days, so 1W and 1M are
// left to be derived.
var intervals = map[marketdata.Timeframe]int{
	marketdata.TF1m: 1, marketdata.TF5m: 5, marketdata.TF15m: 15, marketdata.TF30m: 30,
	marketdata.TF1h: 60, marketdata.TF4h: 240, marketdata.TF1D: 1440,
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

// Connector reads Kraken spot OHLC bars.
type Connector struct {
	rest, stream string
	http         *http.Client
	clk          clock.Clock
	calls        *marketdata.Limiter // REST calls per IP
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
		if _, ok := intervals[tf]; ok {
			tfs = append(tfs, tf)
		}
	}
	return marketdata.ConnectorInfo{
		ID: "kraken", Name: "Kraken", Version: "1.0.0",
		TermsURL:         "https://www.kraken.com/legal/global-terms",
		Auth:             marketdata.AuthNone,
		Freshness:        marketdata.FreshnessRealtime,
		NativeTimeframes: tfs,
		// The ohlc channel serves one interval per symbol on a connection,
		// so every live series is built from 1m bars.
		StreamTimeframes: []marketdata.Timeframe{marketdata.TF1m},
		Limits:           limits,
		SettingsSchema:   `{"type":"object","additionalProperties":false}`,
	}
}

const (
	maxAttempts  = 5
	maxOHLCSize  = 1 << 20
	maxPairsSize = 16 << 20
	// A Cloudflare block gives no Retry-After; Kraken's lockouts last about
	// 20 minutes and its connection bans 10, so this waits a minute.
	blockPause = time.Minute
	lockout    = 20 * time.Minute
)

var limitBackoff = retry.Backoff{Base: time.Second, Max: 5 * time.Minute}

// Instruments implements marketdata.Connector. Kraken drops a delisted pair
// from AssetPairs, which the catalogue sync marks delisted; a pair in any
// state but online is halted.
func (c *Connector) Instruments(ctx context.Context) ([]marketdata.Instrument, error) {
	// assetVersion 1 names pairs as the WebSocket does, such as BTC/USD.
	body, err := c.get(ctx, "/0/public/AssetPairs", url.Values{"assetVersion": {"1"}}, maxPairsSize)
	if err != nil {
		return nil, fmt.Errorf("kraken instruments: %w", err)
	}
	var pairs map[string]struct {
		Base        string `json:"base"`
		Quote       string `json:"quote"`
		TickSize    string `json:"tick_size"`
		LotDecimals int    `json:"lot_decimals"`
		Status      string `json:"status"`
	}
	if err := json.Unmarshal(body, &pairs); err != nil {
		return nil, fmt.Errorf("kraken instruments: %w", err)
	}
	out := make([]marketdata.Instrument, 0, len(pairs))
	for symbol, p := range pairs {
		in := marketdata.Instrument{
			Symbol: symbol, Display: symbol, Kind: marketdata.KindCryptoSpot, Base: p.Base, Quote: p.Quote,
			// Kraken gives volumes' precision, not a step.
			LotSize: math.Pow10(-p.LotDecimals),
			Session: "24x7", Timezone: "UTC", Status: marketdata.StatusHalted,
		}
		if p.Status == "online" {
			in.Status = marketdata.StatusActive
		}
		if in.TickSize, err = feed.ParseDecimal(p.TickSize); err != nil {
			return nil, fmt.Errorf("kraken instruments %s: %w", symbol, err)
		}
		out = append(out, in)
	}
	return out, nil
}

// History implements marketdata.Connector. OHLC serves only the newest 720
// bars, so one request covers all that Kraken has.
func (c *Connector) History(ctx context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	interval, ok := intervals[req.TF]
	if !ok {
		return nil, fmt.Errorf("kraken history: timeframe %v is not available: %w", req.TF, marketdata.ErrRefused)
	}
	if req.From >= req.To {
		return nil, nil
	}
	q := url.Values{
		"pair": {req.Symbol}, "interval": {strconv.Itoa(interval)},
		"since": {strconv.FormatInt(req.From/1000, 10)}, // bars opening at or after it
	}
	body, err := c.get(ctx, "/0/public/OHLC", q, maxOHLCSize)
	if err != nil {
		return nil, fmt.Errorf("kraken history %s %d: %w", req.Symbol, interval, err)
	}
	var res map[string]jsontext.Value
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, fmt.Errorf("kraken history %s %d: %w", req.Symbol, interval, err)
	}
	var rows []ohlc
	if err := json.Unmarshal(res[req.Symbol], &rows); err != nil {
		return nil, fmt.Errorf("kraken history %s %d: %w", req.Symbol, interval, err)
	}
	length := int64(interval) * 60_000
	now := c.clk.Now().UnixMilli()
	var out []marketdata.Candle
	for _, r := range rows {
		// Kraken fills an interval without trades with the previous close,
		// which would be a fabricated bar (03 §2.4); the last row is forming.
		if r.t < req.From || r.t >= req.To || r.n == 0 || r.t+length > now {
			continue
		}
		n := r.n
		out = append(out, marketdata.Candle{TF: req.TF, T: r.t, O: r.o, H: r.h, L: r.l, C: r.c, V: r.v, N: &n})
	}
	return out, nil
}

// get sends a GET to the REST host and returns the response's result. Kraken
// reports errors in the body of a 200; another status comes from Cloudflare
// in front of it. A rate limit pauses every request to the host and this one
// is sent again; a block pauses the host and fails.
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
		var env struct {
			Error  []string       `json:"error"`
			Result jsontext.Value `json:"result"`
		}
		switch {
		case res.StatusCode == http.StatusTooManyRequests:
			c.calls.Pause(retryAfter(res, limitBackoff.Delay(attempt-1)))
			if attempt == maxAttempts {
				return nil, fmt.Errorf("rate limited %d times: HTTP 429", attempt)
			}
			continue
		case res.StatusCode == http.StatusForbidden:
			c.calls.Pause(retryAfter(res, blockPause))
			return nil, fmt.Errorf("HTTP 403: %.200q", body)
		case res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != http.StatusRequestTimeout:
			return nil, fmt.Errorf("%w: HTTP %d: %.200q", marketdata.ErrRefused, res.StatusCode, body)
		case res.StatusCode != http.StatusOK:
			return nil, fmt.Errorf("HTTP %d: %.200q", res.StatusCode, body)
		}
		if err := json.Unmarshal(body, &env); err != nil {
			return nil, fmt.Errorf("decode response: %w", err)
		}
		if len(env.Error) == 0 {
			return env.Result, nil
		}
		msg := strings.Join(env.Error, "; ")
		switch e := env.Error[0]; {
		case strings.HasPrefix(e, "EAPI:Rate limit exceeded"), strings.HasPrefix(e, "EGeneral:Too many requests"),
			strings.HasPrefix(e, "EService:Throttled"), strings.HasPrefix(e, "EService: Throttled"):
			c.calls.Pause(limitBackoff.Delay(attempt - 1))
			if attempt == maxAttempts {
				return nil, fmt.Errorf("rate limited %d times: %s", attempt, msg)
			}
		case strings.HasPrefix(e, "EGeneral:Temporary lockout"):
			c.calls.Ban(lockout)
			return nil, fmt.Errorf("%w: %s", marketdata.ErrBanned, msg)
		case strings.HasPrefix(e, "EQuery:"), strings.HasPrefix(e, "EGeneral:Invalid arguments"):
			return nil, fmt.Errorf("%w: %s", marketdata.ErrRefused, msg)
		default:
			return nil, errors.New(msg)
		}
	}
}

func retryAfter(res *http.Response, fallback time.Duration) time.Duration {
	if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	return fallback
}

// ohlc is one row of OHLC: [time, open, high, low, close, vwap, volume,
// count], with the time in seconds.
type ohlc struct {
	t          int64
	o, h, l, c float64
	v          float64
	n          int32
}

func (r *ohlc) UnmarshalJSON(b []byte) error {
	var row []jsontext.Value
	if err := json.Unmarshal(b, &row); err != nil {
		return err //nolint:wrapcheck // json adds the position
	}
	if len(row) != 8 {
		return fmt.Errorf("OHLC row has %d fields, want 8", len(row))
	}
	var nums [5]string
	err := errors.Join(
		json.Unmarshal(row[0], &r.t), json.Unmarshal(row[7], &r.n),
		json.Unmarshal(row[1], &nums[0]), json.Unmarshal(row[2], &nums[1]), json.Unmarshal(row[3], &nums[2]),
		json.Unmarshal(row[4], &nums[3]), json.Unmarshal(row[6], &nums[4]),
	)
	if err != nil {
		return fmt.Errorf("OHLC row: %w", err)
	}
	r.t *= 1000
	for i, dst := range []*float64{&r.o, &r.h, &r.l, &r.c, &r.v} {
		if *dst, err = feed.ParseDecimal(nums[i]); err != nil {
			return fmt.Errorf("OHLC row: %w", err)
		}
	}
	return nil
}
