// SPDX-License-Identifier: AGPL-3.0-only

// Package bybit is the Bybit v5 connector (04-market-data §3). It reads
// public klines of spot pairs or linear perpetuals, one market per source, and
// needs no account.
package bybit

import (
	"bytes"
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
	"time"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/feed"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/retry"
)

// Hosts, verified 2026-12-28.
const (
	DefaultRESTURL   = "https://api.bybit.com"
	DefaultStreamURL = "wss://stream.bybit.com/v5/public"
)

// Markets a source reads.
const (
	Spot   = "spot"
	Linear = "linear" // USDT and USDC perpetuals
)

var limits = marketdata.Limits{
	MaxBarsPerRequest: 1000,
	// Bybit allows 600 requests in 5 s per IP and asks clients to stay well
	// under it.
	RequestWeight:            300,
	RequestWeightWindow:      5 * time.Second,
	MaxStreamsPerConnection:  500,
	ConnectionAttempts:       500,
	ConnectionAttemptsWindow: 5 * time.Minute,
}

var intervals = map[marketdata.Timeframe]string{
	marketdata.TF1m: "1", marketdata.TF3m: "3", marketdata.TF5m: "5", marketdata.TF15m: "15",
	marketdata.TF30m: "30", marketdata.TF1h: "60", marketdata.TF2h: "120", marketdata.TF4h: "240",
	marketdata.TF6h: "360", marketdata.TF12h: "720", marketdata.TF1D: "D", marketdata.TF1W: "W",
	marketdata.TF1M: "M",
}

// Settings are the source settings of the connector.
var Settings = []marketdata.Setting{
	{ID: "market", Title: "Market: spot pairs, or USDT and USDC perpetuals", Options: []string{Spot, Linear}},
}

// Options configures a Connector. Zero fields take the defaults.
type Options struct {
	RESTURL, StreamURL string
	Market             string // Spot or Linear
	HTTPClient         *http.Client
	Clock              clock.Clock
	// Limiters shares rate limits with other connectors on the same hosts.
	Limiters *marketdata.HostLimiters
	// SilenceTimeout is how long a stream may go without a message before it
	// counts as dead, and PingInterval how often it pings.
	SilenceTimeout, PingInterval time.Duration
}

// FromSettings returns the Options of a source's settings.
func FromSettings(settings map[string]string) (Options, error) {
	switch m := settings["market"]; m {
	case "", Spot:
		return Options{Market: Spot}, nil
	case Linear:
		return Options{Market: Linear}, nil
	default:
		return Options{}, fmt.Errorf("market %q is not spot or linear", m)
	}
}

// Connector reads Bybit klines of one market.
type Connector struct {
	rest, stream, market string
	http                 *http.Client
	clk                  clock.Clock
	calls                *marketdata.Limiter // REST requests per IP
	dials                *marketdata.Limiter // stream connection attempts per IP
	silence, ping        time.Duration
}

var _ marketdata.Connector = (*Connector)(nil)

// New returns a Connector.
func New(o Options) *Connector {
	c := &Connector{rest: o.RESTURL, stream: o.StreamURL, market: o.Market, http: o.HTTPClient, clk: o.Clock, silence: o.SilenceTimeout, ping: o.PingInterval}
	if c.ping == 0 {
		c.ping = pingEvery
	}
	if c.market == "" {
		c.market = Spot
	}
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
	c.calls = hl.Get(host(c.rest)+" requests", limits.RequestWeight, limits.RequestWeightWindow)
	// Bybit counts connections per market.
	c.dials = hl.Get(host(c.stream)+" "+c.market+" connections", limits.ConnectionAttempts, limits.ConnectionAttemptsWindow)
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
	tfs := make([]marketdata.Timeframe, 0, len(intervals))
	for tf := marketdata.TF1m; tf <= marketdata.TF1M; tf++ {
		tfs = append(tfs, tf)
	}
	return marketdata.ConnectorInfo{
		ID: "bybit", Name: "Bybit", Version: "1.0.0",
		TermsURL:         "https://www.bybit.com/en/help-center/article/Terms-of-Service",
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
	maxPageSize = 8 << 20
	// Bybit says to wait at least 10 minutes after "403, access too frequent".
	ipBan = 10 * time.Minute
)

var limitBackoff = retry.Backoff{Base: time.Second, Max: time.Minute}

// Instruments implements marketdata.Connector. Spot lists every pair in one
// page; linear contracts come in pages, and only perpetuals are kept.
func (c *Connector) Instruments(ctx context.Context) ([]marketdata.Instrument, error) {
	q := url.Values{"category": {c.market}}
	if c.market == Linear {
		q.Set("limit", "1000")
	}
	var out []marketdata.Instrument
	for {
		var page instrumentsPage
		if err := c.get(ctx, "/v5/market/instruments-info", q, &page); err != nil {
			return nil, fmt.Errorf("bybit instruments: %w", err)
		}
		for _, s := range page.List {
			if c.market == Linear && s.ContractType != "LinearPerpetual" {
				continue
			}
			in, err := s.instrument(c.market)
			if err != nil {
				return nil, fmt.Errorf("bybit instruments %s: %w", s.Symbol, err)
			}
			out = append(out, in)
		}
		if c.market == Spot || page.NextPageCursor == "" {
			return out, nil
		}
		q.Set("cursor", page.NextPageCursor)
	}
}

type instrumentsPage struct {
	List           []instrumentInfo `json:"list"`
	NextPageCursor string           `json:"nextPageCursor"`
}

type instrumentInfo struct {
	Symbol       string `json:"symbol"`
	Status       string `json:"status"`
	BaseCoin     string `json:"baseCoin"`
	QuoteCoin    string `json:"quoteCoin"`
	ContractType string `json:"contractType"`
	PriceFilter  struct {
		TickSize string `json:"tickSize"`
	} `json:"priceFilter"`
	LotSizeFilter struct {
		BasePrecision string `json:"basePrecision"` // spot
		QtyStep       string `json:"qtyStep"`       // linear
	} `json:"lotSizeFilter"`
}

func (s instrumentInfo) instrument(market string) (marketdata.Instrument, error) {
	in := marketdata.Instrument{
		Symbol: s.Symbol, Display: s.BaseCoin + "/" + s.QuoteCoin, Kind: marketdata.KindCryptoSpot,
		Base: s.BaseCoin, Quote: s.QuoteCoin, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusHalted,
	}
	lot := s.LotSizeFilter.BasePrecision
	if market == Linear {
		in.Display += " perpetual"
		in.Kind, lot = marketdata.KindCryptoPerp, s.LotSizeFilter.QtyStep
	}
	if s.Status == "Trading" {
		in.Status = marketdata.StatusActive
	}
	return in, parseDecimals([]string{s.PriceFilter.TickSize, lot}, &in.TickSize, &in.LotSize)
}

// History implements marketdata.Connector. Bybit returns the newest bars of
// the range first, both ends included, so it pages back from the range's end.
func (c *Connector) History(ctx context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	interval, ok := intervals[req.TF]
	if !ok {
		return nil, fmt.Errorf("bybit history: timeframe %v is not available: %w", req.TF, marketdata.ErrRefused)
	}
	now := c.clk.Now().UnixMilli()
	var out []marketdata.Candle
	for end := req.To - 1; end >= req.From; {
		q := url.Values{
			"category": {c.market}, "symbol": {req.Symbol}, "interval": {interval},
			"start": {strconv.FormatInt(req.From, 10)}, "end": {strconv.FormatInt(end, 10)},
			"limit": {strconv.Itoa(limits.MaxBarsPerRequest)},
		}
		var page struct {
			List []kline `json:"list"`
		}
		if err := c.get(ctx, "/v5/market/kline", q, &page); err != nil {
			return nil, fmt.Errorf("bybit history %s %s: %w", req.Symbol, interval, err)
		}
		for i := len(page.List) - 1; i >= 0; i-- {
			k := page.List[i]
			if k.t < req.From || k.t > end {
				continue
			}
			// The forming bar comes with the last traded price as its close.
			if marketdata.NextBarT(k.t, req.TF, "24x7") > now {
				continue
			}
			out = append(out, k.candle(req.TF))
		}
		if len(page.List) < limits.MaxBarsPerRequest {
			break
		}
		end = page.List[len(page.List)-1].t - 1
	}
	// Each page is older than the one before it.
	slices.SortFunc(out, func(a, b marketdata.Candle) int { return cmp.Compare(a.T, b.T) })
	return out, nil
}

// get sends a GET to the REST host and decodes the result of its
// {"retCode","retMsg","result"} answer into out. A rate limit pauses every
// request to the host and this one is sent again; "403, access too frequent"
// bans the IP for 10 minutes, and any other 403 is Bybit refusing the
// country.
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
			RetCode int            `json:"retCode"`
			RetMsg  string         `json:"retMsg"`
			Result  jsontext.Value `json:"result"`
		}
		decoded := json.Unmarshal(body, &env) == nil
		switch {
		case res.StatusCode == http.StatusForbidden && bytes.Contains(bytes.ToLower(body), []byte("too frequent")):
			c.calls.Ban(ipBan)
			return fmt.Errorf("%w: %.200q", marketdata.ErrBanned, body)
		case res.StatusCode == http.StatusForbidden || decoded && env.RetCode == 10009:
			return fmt.Errorf("%w: HTTP %d", marketdata.ErrRegion, res.StatusCode)
		case res.StatusCode == http.StatusTooManyRequests || decoded && (env.RetCode == 10006 || env.RetCode == 10018):
			c.calls.Pause(limitBackoff.Delay(attempt - 1))
			if attempt == maxAttempts {
				return fmt.Errorf("rate limited %d times", attempt)
			}
			continue
		case res.StatusCode >= 500:
			return fmt.Errorf("HTTP %d: %.200q", res.StatusCode, body)
		case !decoded:
			return fmt.Errorf("HTTP %d: not JSON: %.200q", res.StatusCode, body)
		case env.RetCode != 0:
			// 10001 is a bad parameter, such as an unknown symbol.
			return fmt.Errorf("%w: %s (retCode %d)", marketdata.ErrRefused, env.RetMsg, env.RetCode)
		}
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("decode result: %w", err)
		}
		return nil
	}
}

// kline is one row of /v5/market/kline: [start, open, high, low, close,
// volume, turnover], all strings.
type kline struct {
	t                 int64
	o, h, l, c, v, qv float64
}

func (k *kline) UnmarshalJSON(b []byte) error {
	var row []string
	if err := json.Unmarshal(b, &row); err != nil {
		return err //nolint:wrapcheck // json adds the position
	}
	if len(row) < 7 {
		return fmt.Errorf("kline has %d fields, want 7", len(row))
	}
	t, err := strconv.ParseInt(row[0], 10, 64)
	if err != nil {
		return fmt.Errorf("kline start: %w", err)
	}
	k.t = t
	return parseDecimals(row[1:7], &k.o, &k.h, &k.l, &k.c, &k.v, &k.qv)
}

func (k kline) candle(tf marketdata.Timeframe) marketdata.Candle {
	qv := k.qv
	return marketdata.Candle{TF: tf, T: k.t, O: k.o, H: k.h, L: k.l, C: k.c, V: k.v, QV: &qv}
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
