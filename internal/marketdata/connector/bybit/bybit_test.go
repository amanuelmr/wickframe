// SPDX-License-Identifier: AGPL-3.0-only

package bybit_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/bybit"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/pkg/connectortest"
)

const (
	t0     = int64(1_767_225_600_000) // 2026-01-01T00:00:00Z
	minute = int64(60_000)
)

var fixtures = filepath.Join("..", "..", "..", "..", "testdata", "connectors", "bybit")

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtures, name)) //nolint:gosec // fixture names are constants
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func streamLines(t *testing.T) [][]byte {
	t.Helper()
	return bytes.Split(bytes.TrimSpace(fixture(t, "kline_stream.jsonl")), []byte("\n"))
}

// source simulates Bybit's REST host: GET /v5/market/kline over a synthetic
// 1m series of bars from t0, newest first, both ends included and limit capped
// at 1000, and the instruments fixtures. Queued responses are served first.
type source struct {
	bars int

	mu       sync.Mutex
	queued   []*http.Response
	requests []string
}

func (s *source) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := req.Context().Err(); err != nil {
		return nil, fmt.Errorf("round trip: %w", err)
	}
	s.requests = append(s.requests, req.URL.Path+"?"+req.URL.RawQuery)
	if len(s.queued) > 0 {
		res := s.queued[0]
		s.queued = s.queued[1:]
		return res, nil
	}
	q := req.URL.Query()
	if req.URL.Path == "/v5/market/instruments-info" {
		name := "instruments_" + q.Get("category") + ".json"
		if q.Get("cursor") != "" {
			name = "instruments_linear_2.json"
		}
		b, err := os.ReadFile(filepath.Join(fixtures, name)) //nolint:gosec // fixture names are constants
		if err != nil {
			return nil, fmt.Errorf("round trip: %w", err)
		}
		return response(http.StatusOK, string(b)), nil
	}
	start, _ := strconv.ParseInt(q.Get("start"), 10, 64)
	end, _ := strconv.ParseInt(q.Get("end"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	limit = min(limit, 1000)
	rows := []string{}
	for i := s.bars - 1; i >= 0 && len(rows) < limit; i-- {
		if t := t0 + int64(i)*minute; t >= start && t <= end {
			rows = append(rows, row(i))
		}
	}
	return response(http.StatusOK, `{"retCode":0,"retMsg":"OK","result":{"category":"spot","symbol":"BTCUSDT","list":[`+strings.Join(rows, ",")+`]},"retExtInfo":{},"time":0}`), nil
}

func (s *source) queue(status int, body string) {
	s.queued = append(s.queued, response(status, body)) //nolint:bodyclose // the client under test closes it
}

func response(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)),
	}
}

// row is bar i in the format of kline.json, with made-up prices.
func row(i int) string {
	o := 100 + float64(i%20)/4
	return fmt.Sprintf(`["%d","%.2f","%.2f","%.2f","%.2f","2","%.2f"]`, t0+int64(i)*minute, o, o+1, o-1, o+0.5, 2*o)
}

// later is the bubble's clock moved to 2030, so the 2026 test bars have closed.
type later struct{}

func (later) Now() time.Time { return time.Now().AddDate(30, 0, 0).UTC() }

func newConnector(src http.RoundTripper, now time.Time, streamURL string, market string) *bybit.Connector {
	return bybit.New(bybit.Options{
		HTTPClient: &http.Client{Transport: src}, StreamURL: streamURL, Market: market, Clock: clock.NewFake(now),
	})
}

type request struct {
	Op   string   `json:"op"`
	Args []string `json:"args"`
}

// streamServer accepts clients on /spot, passes on each request it reads,
// and once the client has subscribed to every topic in want sends then,
// closing the connection after it if drop is set. A subscribe is answered
// with reply when set.
type streamServer struct {
	want  []string
	then  [][]byte
	reply []byte
	drop  bool
	got   chan request
}

func (sv *streamServer) start(t *testing.T) string {
	t.Helper()
	sv.got = make(chan request, 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/spot" {
			http.NotFound(w, r)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow() //nolint:errcheck // test server
		var topics []string
		for {
			_, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var req request
			if json.Unmarshal(data, &req) != nil {
				return
			}
			select {
			case sv.got <- req:
			default:
			}
			if req.Op == "ping" {
				_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"success":true,"ret_msg":"pong","op":"ping"}`))
			}
			if req.Op != "subscribe" {
				continue
			}
			if sv.reply != nil {
				_ = c.Write(r.Context(), websocket.MessageText, sv.reply)
				continue
			}
			topics = append(topics, req.Args...)
			if !slices.Equal(topics, sv.want) {
				continue
			}
			for _, m := range sv.then {
				if c.Write(r.Context(), websocket.MessageText, m) != nil {
					return
				}
			}
			if sv.drop {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

var btc1m = marketdata.StreamSub{Symbol: "BTCUSDT", TF: marketdata.TF1m}

func TestConformance(t *testing.T) {
	connectortest.Run(t, connectortest.Fixture{
		New: func(t *testing.T) marketdata.Connector {
			sv := &streamServer{want: []string{"kline.1.BTCUSDT"}, then: streamLines(t)}
			return newConnector(&source{bars: 2500}, time.UnixMilli(t0+3000*minute), sv.start(t), bybit.Spot)
		},
		// 2100 bars take three requests of at most 1000.
		History: marketdata.HistoryRequest{Symbol: "BTCUSDT", TF: marketdata.TF1m, From: t0, To: t0 + 2100*minute},
		Empty:   marketdata.HistoryRequest{Symbol: "BTCUSDT", TF: marketdata.TF1m, From: t0 - 100*minute, To: t0},
		Stream:  btc1m,
		Dropped: func(t *testing.T) marketdata.Connector {
			sv := &streamServer{want: []string{"kline.1.BTCUSDT"}, then: streamLines(t)[:3], drop: true}
			return newConnector(&source{}, time.UnixMilli(t0), sv.start(t), bybit.Spot)
		},
	})
}

func TestHistoryParsesTheKlineFixtureAndLeavesOutTheFormingBar(t *testing.T) {
	src := &source{}
	src.queue(http.StatusOK, string(fixture(t, "kline.json")))
	// The third bar closes at t0+3m, after this clock's time.
	c := newConnector(src, time.UnixMilli(t0+2*minute+30_000), "", bybit.Spot)

	got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTCUSDT", TF: marketdata.TF1m, From: t0, To: t0 + 3*minute})
	if err != nil {
		t.Fatal(err)
	}
	qv0, qv1 := 1256.25, 806.0
	want := []marketdata.Candle{
		{TF: marketdata.TF1m, T: t0, O: 100, H: 101.5, L: 99.5, C: 101, V: 12.5, QV: &qv0},
		{TF: marketdata.TF1m, T: t0 + minute, O: 101, H: 102, L: 100.25, C: 100.75, V: 8, QV: &qv1},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("candles (-want +got):\n%s", diff)
	}
	if q := src.requests[0]; !strings.Contains(q, "category=spot") || !strings.Contains(q, "interval=1&") {
		t.Errorf("asked %s, want spot 1-minute klines", q)
	}
}

func TestHistoryPagesBackFromTheEndOfTheRange(t *testing.T) {
	src := &source{bars: 2500}
	c := newConnector(src, time.UnixMilli(t0+3000*minute), "", bybit.Spot)
	got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTCUSDT", TF: marketdata.TF1m, From: t0, To: t0 + 2100*minute})
	if err != nil || len(got) != 2100 || got[0].T != t0 || got[2099].T != t0+2099*minute {
		t.Fatalf("History = %d bars, %v; want the 2100 bars oldest first", len(got), err)
	}
	ends := make([]string, 0, len(src.requests))
	for _, r := range src.requests {
		u, _ := http.NewRequest(http.MethodGet, "http://x"+r, nil) //nolint:noctx // parses the query only
		ends = append(ends, u.URL.Query().Get("end"))
	}
	want := []string{strconv.FormatInt(t0+2100*minute-1, 10), strconv.FormatInt(t0+1100*minute-1, 10), strconv.FormatInt(t0+100*minute-1, 10)}
	if !slices.Equal(ends, want) {
		t.Errorf("ends %v, want %v", ends, want)
	}
}

func TestARateLimitPausesTheHostThenRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &source{bars: 10}
		src.queue(http.StatusOK, string(fixture(t, "error_rate_limit.json")))
		src.queue(http.StatusTooManyRequests, "")
		c := bybit.New(bybit.Options{HTTPClient: &http.Client{Transport: src}, Clock: later{}})
		start := time.Now()
		got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTCUSDT", TF: marketdata.TF1m, From: t0, To: t0 + 10*minute})
		if err != nil || len(got) != 10 || len(src.requests) != 3 {
			t.Fatalf("History = %d bars, %v after %d requests; want 10 after two retries", len(got), err, len(src.requests))
		}
		if waited := time.Since(start); waited > 3*time.Second {
			t.Errorf("waited %v, want at most the 1 s and 2 s backoff ceilings", waited)
		}
	})
}

func TestA403IsABanWhenTooFrequentAndARegionBlockOtherwise(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &source{bars: 10}
		req := marketdata.HistoryRequest{Symbol: "BTCUSDT", TF: marketdata.TF1m, From: t0, To: t0 + 10*minute}
		c := bybit.New(bybit.Options{HTTPClient: &http.Client{Transport: src}, Clock: later{}})

		src.queue(http.StatusForbidden, string(fixture(t, "error_region.html")))
		if _, err := c.History(t.Context(), req); !errors.Is(err, marketdata.ErrRegion) || !errors.Is(err, marketdata.ErrRefused) {
			t.Errorf("History = %v, want ErrRegion, which is refused", err)
		}
		src.queue(http.StatusOK, `{"retCode":10009,"retMsg":"Service Restricted","result":{}}`)
		if _, err := c.History(t.Context(), req); !errors.Is(err, marketdata.ErrRegion) {
			t.Errorf("History = %v, want ErrRegion for retCode 10009", err)
		}

		src.queue(http.StatusForbidden, "403, access too frequent")
		if _, err := c.History(t.Context(), req); !errors.Is(err, marketdata.ErrBanned) {
			t.Fatalf("History = %v, want ErrBanned", err)
		}
		sent := len(src.requests)
		if _, err := c.History(t.Context(), req); !errors.Is(err, marketdata.ErrBanned) || len(src.requests) != sent {
			t.Fatalf("History during the ban = %v, want ErrBanned without sending", err)
		}
		time.Sleep(10 * time.Minute)
		if got, err := c.History(t.Context(), req); err != nil || len(got) != 10 {
			t.Fatalf("History after the ban = %d bars, %v", len(got), err)
		}
	})
}

func TestABadParameterIsRefused(t *testing.T) {
	src := &source{}
	src.queue(http.StatusOK, `{"retCode":10001,"retMsg":"Not supported symbols","result":{}}`)
	_, err := newConnector(src, time.UnixMilli(t0), "", bybit.Spot).History(t.Context(), marketdata.HistoryRequest{Symbol: "NOPE", TF: marketdata.TF1m, From: t0, To: t0 + minute})
	if !errors.Is(err, marketdata.ErrRefused) || !strings.Contains(err.Error(), "Not supported symbols (retCode 10001)") {
		t.Errorf("History = %v, want refused with Bybit's message", err)
	}
}

func TestInstrumentsOfEachMarket(t *testing.T) {
	spot, err := newConnector(&source{}, time.UnixMilli(t0), "", bybit.Spot).Instruments(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []marketdata.Instrument{
		{Symbol: "BTCUSDT", Display: "BTC/USDT", Kind: marketdata.KindCryptoSpot, Base: "BTC", Quote: "USDT", TickSize: 0.01, LotSize: 0.000001, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusActive},
		{Symbol: "NEWUSDT", Display: "NEW/USDT", Kind: marketdata.KindCryptoSpot, Base: "NEW", Quote: "USDT", TickSize: 0.0001, LotSize: 0.01, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusHalted},
	}
	if diff := cmp.Diff(want, spot); diff != "" {
		t.Errorf("spot (-want +got):\n%s", diff)
	}

	src := &source{}
	linear, err := newConnector(src, time.UnixMilli(t0), "", bybit.Linear).Instruments(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want = []marketdata.Instrument{
		{Symbol: "BTCUSDT", Display: "BTC/USDT perpetual", Kind: marketdata.KindCryptoPerp, Base: "BTC", Quote: "USDT", TickSize: 0.1, LotSize: 0.001, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusActive},
		{Symbol: "ETHPERP", Display: "ETH/USDC perpetual", Kind: marketdata.KindCryptoPerp, Base: "ETH", Quote: "USDC", TickSize: 0.05, LotSize: 0.01, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusHalted},
	}
	if diff := cmp.Diff(want, linear); diff != "" {
		t.Errorf("linear, the dated future left out (-want +got):\n%s", diff)
	}
	if len(src.requests) != 2 || !strings.Contains(src.requests[1], "cursor=first") {
		t.Errorf("requests %v, want the second page by its cursor", src.requests)
	}
}

func TestFromSettingsTakesTheMarket(t *testing.T) {
	for in, want := range map[string]string{"": bybit.Spot, "spot": bybit.Spot, "linear": bybit.Linear} {
		if o, err := bybit.FromSettings(map[string]string{"market": in}); err != nil || o.Market != want {
			t.Errorf("FromSettings(%q) = %v, %v; want %s", in, o.Market, err, want)
		}
	}
	if _, err := bybit.FromSettings(map[string]string{"market": "inverse"}); err == nil {
		t.Error("FromSettings(inverse) succeeded")
	}
}

type sinkFunc func(marketdata.CandleUpdate)

func (f sinkFunc) Candle(u marketdata.CandleUpdate) { f(u) }

// runStream runs Stream until want updates arrive or it returns, then stops it
// and returns the updates and Stream's error.
func runStream(t *testing.T, c *bybit.Connector, subs []marketdata.StreamSub, want int) ([]marketdata.CandleUpdate, error) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	updates := make(chan marketdata.CandleUpdate, want)
	done := make(chan error, 1)
	go func() { done <- c.Stream(ctx, subs, nil, sinkFunc(func(u marketdata.CandleUpdate) { updates <- u })) }()
	var got []marketdata.CandleUpdate
	for len(got) < want {
		select {
		case u := <-updates:
			got = append(got, u)
		case err := <-done:
			return got, err
		case <-time.After(10 * time.Second):
			t.Fatalf("got %d updates in 10s, want %d", len(got), want)
		}
	}
	stop()
	return got, <-done
}

func TestStreamTranslatesTheFixtureInOrder(t *testing.T) {
	sv := &streamServer{want: []string{"kline.1.BTCUSDT", "kline.60.ETHUSDT"}, then: streamLines(t)}
	c := newConnector(&source{}, time.UnixMilli(t0), sv.start(t), bybit.Spot)
	got, err := runStream(t, c, []marketdata.StreamSub{btc1m, {Symbol: "ETHUSDT", TF: marketdata.TF1h}}, 4)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Stream after cancel = %v, want context.Canceled", err)
	}
	want := []marketdata.CandleUpdate{
		{Sub: btc1m, T: t0, O: 100, H: 100.5, L: 100, C: 100.5, V: 1.25},
		{Sub: btc1m, T: t0, O: 100, H: 100.5, L: 99.5, C: 99.75, V: 3},
		{Sub: btc1m, T: t0, O: 100, H: 100.5, L: 99.5, C: 100.25, V: 4, Closed: true},
		{Sub: btc1m, T: t0 + minute, O: 100.25, H: 100.25, L: 100.25, C: 100.25, V: 0.1},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("updates (-want +got):\n%s", diff)
	}
}

func TestStreamSubscribesInBatchesOfTenAndPings(t *testing.T) {
	subs := make([]marketdata.StreamSub, 25)
	want := make([]string, len(subs))
	for i := range subs {
		subs[i] = marketdata.StreamSub{Symbol: fmt.Sprintf("SYM%02dUSDT", i), TF: marketdata.TF5m}
		want[i] = fmt.Sprintf("kline.5.SYM%02dUSDT", i)
	}
	sv := &streamServer{want: want}
	c := newConnector(&source{}, time.UnixMilli(t0), sv.start(t), bybit.Spot)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- c.Stream(ctx, subs, nil, sinkFunc(func(marketdata.CandleUpdate) {})) }()
	var sizes []int
	for len(sizes) < 3 {
		r := <-sv.got
		sizes = append(sizes, len(r.Args))
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Stream after cancel = %v, want context.Canceled", err)
	}
	if !slices.Equal(sizes, []int{10, 10, 5}) {
		t.Errorf("subscribe batches of %v topics, want [10 10 5]", sizes)
	}
	if err := c.Stream(t.Context(), make([]marketdata.StreamSub, 501), nil, nil); err == nil {
		t.Error("Stream of 501 subscriptions succeeded")
	}
}

func TestStreamPingsSoAQuietMarketStaysConnected(t *testing.T) {
	sv := &streamServer{want: []string{"kline.1.BTCUSDT"}}
	c := bybit.New(bybit.Options{StreamURL: sv.start(t), SilenceTimeout: 300 * time.Millisecond, PingInterval: 50 * time.Millisecond})
	ctx, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer stop()
	start := time.Now()
	err := c.Stream(ctx, []marketdata.StreamSub{btc1m}, nil, sinkFunc(func(marketdata.CandleUpdate) {}))
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) < 1400*time.Millisecond {
		t.Fatalf("Stream = %v after %v, want it alive until the context ends", err, time.Since(start))
	}
	pings := 0
	for len(sv.got) > 0 {
		if r := <-sv.got; r.Op == "ping" {
			pings++
		}
	}
	if pings < 10 {
		t.Errorf("sent %d pings in 1.5 s, want one each 50 ms", pings)
	}
}

func TestStreamEndsWhenASubscribeFails(t *testing.T) {
	sv := &streamServer{want: []string{"kline.1.BTCUSDT"}, reply: fixture(t, "subscribe_failed.json")}
	_, err := runStream(t, newConnector(&source{}, time.UnixMilli(t0), sv.start(t), bybit.Spot), []marketdata.StreamSub{btc1m}, 1)
	if err == nil || !strings.Contains(err.Error(), "handler not found") {
		t.Errorf("Stream = %v, want Bybit's subscribe error", err)
	}
}

func TestStreamEndsWhenTheServerGoesQuiet(t *testing.T) {
	sv := &streamServer{want: []string{"kline.1.BTCUSDT"}, then: streamLines(t)[:3]}
	c := bybit.New(bybit.Options{StreamURL: sv.start(t), SilenceTimeout: 200 * time.Millisecond})
	got, err := runStream(t, c, []marketdata.StreamSub{btc1m}, 2)
	if len(got) != 1 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stream = %d updates, %v; want 1 update, then the read deadline's error", len(got), err)
	}
}

func TestStreamChangesSubscriptionsOnTheOpenConnection(t *testing.T) {
	sv := &streamServer{want: []string{"kline.1.BTCUSDT"}}
	c := newConnector(&source{}, time.UnixMilli(t0), sv.start(t), bybit.Spot)
	ctx, stop := context.WithCancel(t.Context())
	changes := make(chan []marketdata.StreamSub, 1)
	done := make(chan error, 1)
	go func() {
		done <- c.Stream(ctx, []marketdata.StreamSub{btc1m}, changes, sinkFunc(func(marketdata.CandleUpdate) {}))
	}()
	if r := <-sv.got; r.Op != "subscribe" {
		t.Fatalf("first request %+v, want the subscribe", r)
	}
	changes <- []marketdata.StreamSub{{Symbol: "ETHUSDT", TF: marketdata.TF1m}}
	var got []request
	for len(got) < 2 {
		if r := <-sv.got; r.Op != "ping" {
			got = append(got, r)
		}
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Stream after cancel = %v, want context.Canceled", err)
	}
	want := []request{{Op: "unsubscribe", Args: []string{"kline.1.BTCUSDT"}}, {Op: "subscribe", Args: []string{"kline.1.ETHUSDT"}}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

func TestLive(t *testing.T) {
	if os.Getenv("WICKFRAME_TEST_LIVE") == "" {
		t.Skip("WICKFRAME_TEST_LIVE is not set")
	}
	for _, market := range []string{bybit.Spot, bybit.Linear} {
		t.Run(market, func(t *testing.T) {
			c := bybit.New(bybit.Options{Market: market})
			list, err := c.Instruments(t.Context())
			if errors.Is(err, marketdata.ErrRegion) {
				t.Skipf("Bybit refuses this runner's region: %v", err)
			}
			if err != nil || !slices.ContainsFunc(list, func(in marketdata.Instrument) bool { return in.Symbol == "BTCUSDT" }) {
				t.Fatalf("Instruments = %d, %v; want BTCUSDT among them", len(list), err)
			}
			now := time.Now()
			to := now.Truncate(time.Minute).UnixMilli()
			// 1500 minutes take two pages.
			from := to - 1500*minute
			bars, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTCUSDT", TF: marketdata.TF1m, From: from, To: to})
			if err != nil || len(bars) != 1500 {
				t.Fatalf("History 1m = %d bars, %v; want every minute of BTCUSDT", len(bars), err)
			}
			for i, b := range bars {
				if b.T != from+int64(i)*minute {
					t.Fatalf("bar %d opens at %v, want %v", i, time.UnixMilli(b.T).UTC(), time.UnixMilli(from+int64(i)*minute).UTC())
				}
			}
			days, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTCUSDT", TF: marketdata.TF1D, From: to - 30*24*60*minute, To: to})
			if err != nil || len(days) < 29 || len(days) > 30 || days[0].T%(24*60*minute) != 0 {
				t.Fatalf("History 1D = %d bars, %v; want 29 or 30 days from UTC midnight", len(days), err)
			}

			ctx, stop := context.WithTimeout(t.Context(), 2*time.Minute)
			defer stop()
			got := make(chan marketdata.CandleUpdate, 1)
			err = c.Stream(ctx, []marketdata.StreamSub{btc1m}, nil, sinkFunc(func(u marketdata.CandleUpdate) {
				select {
				case got <- u:
					stop()
				default:
				}
			}))
			if len(got) == 0 {
				t.Fatalf("Stream = %v before any update", err)
			}
			u := <-got
			t.Logf("%d instruments, %d minutes, %d days; streamed %+v", len(list), len(bars), len(days), u)
		})
	}
}
