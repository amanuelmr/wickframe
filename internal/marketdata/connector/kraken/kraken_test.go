// SPDX-License-Identifier: AGPL-3.0-only

package kraken_test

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
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/kraken"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/pkg/connectortest"
)

const (
	t0     = int64(1_767_225_600_000) // 2026-01-01T00:00:00Z
	minute = int64(60_000)
)

var fixtures = filepath.Join("..", "..", "..", "..", "testdata", "connectors", "kraken")

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtures, name)) //nolint:gosec // fixture names are constants
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// source simulates Kraken's REST host: OHLC answers with the newest 720
// closed 1m bars of a synthetic series up to the clock's forming bar, and the
// forming bar, from since on, as Kraken documents. Queued responses are
// served first.
type source struct {
	now int64 // the forming bar's open time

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
	if req.URL.Path == "/0/public/AssetPairs" {
		b, err := os.ReadFile(filepath.Join(fixtures, "asset_pairs.json")) //nolint:gosec // a fixed fixture path
		if err != nil {
			return nil, fmt.Errorf("round trip: %w", err)
		}
		return response(http.StatusOK, string(b)), nil
	}
	since, _ := strconv.ParseInt(req.URL.Query().Get("since"), 10, 64)
	rows := []string{}
	for i := s.now/minute - 720; i <= s.now/minute; i++ {
		if i*minute >= since*1000 {
			rows = append(rows, row(i))
		}
	}
	return response(http.StatusOK, fmt.Sprintf(`{"error":[],"result":{"BTC/USD":[%s],"last":%d}}`, strings.Join(rows, ","), (s.now-minute)/1000)), nil
}

func (s *source) queue(status int, retryAfter, body string) {
	res := response(status, body) //nolint:bodyclose // the client under test closes it
	if retryAfter != "" {
		res.Header.Set("Retry-After", retryAfter)
	}
	s.queued = append(s.queued, res) //nolint:bodyclose // the client under test closes it
}

func response(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status, Header: http.Header{"Content-Type": {"application/json; charset=utf-8"}},
		Body: io.NopCloser(strings.NewReader(body)),
	}
}

// row is the bar opening at minute i in the format of ohlc.json, with
// made-up prices.
func row(i int64) string {
	o := 100 + float64(i%20)/4
	return fmt.Sprintf(`[%d,"%.1f","%.1f","%.1f","%.1f","%.1f","%.8f",%d]`, i*60, o, o+1, o-1, o+0.5, o, 2.0, i%50+1)
}

func newConnector(src http.RoundTripper, now time.Time, streamURL string) *kraken.Connector {
	return kraken.New(kraken.Options{HTTPClient: &http.Client{Transport: src}, StreamURL: streamURL, Clock: clock.NewFake(now)})
}

type request struct {
	Method string `json:"method"`
	Params struct {
		Channel  string   `json:"channel"`
		Symbol   []string `json:"symbol"`
		Interval int      `json:"interval"`
		Snapshot *bool    `json:"snapshot"`
	} `json:"params"`
	ReqID int `json:"req_id"`
}

// streamServer accepts one client and, for each request it reads, passes it
// on and sends reply's answer; once the client has subscribed it sends then,
// and closes the connection if drop is set.
type streamServer struct {
	then  [][]byte
	reply func(r request) string // nil acknowledges
	drop  bool
	got   chan request
}

func (sv *streamServer) start(t *testing.T) string {
	t.Helper()
	sv.got = make(chan request, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow() //nolint:errcheck // test server
		for first := true; ; first = false {
			_, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var req request
			if json.Unmarshal(data, &req) != nil {
				return
			}
			sv.got <- req
			answer := fmt.Sprintf(`{"method":%q,"req_id":%d,"result":{"channel":"ohlc","interval":1,"symbol":"BTC/USD"},"success":true}`, req.Method, req.ReqID)
			if sv.reply != nil {
				answer = sv.reply(req)
			}
			if c.Write(r.Context(), websocket.MessageText, []byte(answer)) != nil {
				return
			}
			if !first {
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

func fixtureLines(t *testing.T) [][]byte {
	t.Helper()
	return bytes.Split(bytes.TrimSpace(fixture(t, "ohlc_stream.jsonl")), []byte("\n"))
}

var btc1m = marketdata.StreamSub{Symbol: "BTC/USD", TF: marketdata.TF1m}

// from is a clock for tests in a bubble: it starts at the given time and
// moves with the bubble's.
type from time.Duration

func startingAt(ms int64) from { return from(time.Until(time.UnixMilli(ms))) }

func (f from) Now() time.Time { return time.Now().Add(time.Duration(f)).UTC() }

func TestConformance(t *testing.T) {
	now := t0 + 1000*minute
	connectortest.Run(t, connectortest.Fixture{
		New: func(t *testing.T) marketdata.Connector {
			sv := &streamServer{then: fixtureLines(t)}
			return newConnector(&source{now: now}, time.UnixMilli(now+30_000), sv.start(t))
		},
		History: marketdata.HistoryRequest{Symbol: "BTC/USD", TF: marketdata.TF1m, From: now - 500*minute, To: now - 10*minute},
		Empty:   marketdata.HistoryRequest{Symbol: "BTC/USD", TF: marketdata.TF1m, From: now + 10*minute, To: now + 20*minute},
		Stream:  btc1m,
		Dropped: func(t *testing.T) marketdata.Connector {
			sv := &streamServer{then: fixtureLines(t)[:1], drop: true}
			return newConnector(&source{now: now}, time.UnixMilli(now), sv.start(t))
		},
	})
}

func TestHistoryLeavesOutBarsWithoutTradesAndTheFormingBar(t *testing.T) {
	src := &source{}
	src.queue(http.StatusOK, "", string(fixture(t, "ohlc.json")))
	c := newConnector(src, time.UnixMilli(t0+3*minute+30_000), "")

	got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC/USD", TF: marketdata.TF1m, From: t0, To: t0 + 10*minute})
	if err != nil {
		t.Fatal(err)
	}
	n0, n1 := int32(42), int32(17)
	want := []marketdata.Candle{
		{TF: marketdata.TF1m, T: t0, O: 100, H: 101.5, L: 99.5, C: 101, V: 12.5, N: &n0},
		{TF: marketdata.TF1m, T: t0 + minute, O: 101, H: 102, L: 100.2, C: 100.7, V: 8, N: &n1},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("candles (-want +got):\n%s", diff)
	}
	if want := []string{"/0/public/OHLC?interval=1&pair=BTC%2FUSD&since=1767225600"}; !cmp.Equal(want, src.requests) {
		t.Errorf("requests = %q, want %q", src.requests, want)
	}
}

func TestHistoryOfAPageWithOnlyTheFormingBarIsEmpty(t *testing.T) {
	src := &source{}
	src.queue(http.StatusOK, "", string(fixture(t, "ohlc_empty.json")))
	c := newConnector(src, time.UnixMilli(t0+30_000), "")
	got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC/USD", TF: marketdata.TF1m, From: t0 - 10*minute, To: t0 + minute})
	if err != nil || len(got) != 0 {
		t.Errorf("History = %+v, %v; want no bars", got, err)
	}
}

func TestHistoryKeepsToTheRange(t *testing.T) {
	now := t0 + 1000*minute
	c := newConnector(&source{now: now}, time.UnixMilli(now+30_000), "")
	got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC/USD", TF: marketdata.TF1m, From: now - 5*minute, To: now - 2*minute})
	if err != nil || len(got) != 3 || got[0].T != now-5*minute || got[2].T != now-3*minute {
		t.Errorf("History = %d bars, %v; want the 3 in the range", len(got), err)
	}
}

func TestARateLimitPausesTheHostThenRetries(t *testing.T) {
	for _, tt := range []struct {
		name       string
		status     int
		retryAfter string
		body       string
	}{
		{"HTTP 429", http.StatusTooManyRequests, "3", ""},
		{"rate limit error", http.StatusOK, "", string(fixture(t, "error_rate_limit.json"))},
	} {
		synctest.Test(t, func(t *testing.T) {
			now := t0 + 1000*minute
			src := &source{now: now}
			src.queue(tt.status, tt.retryAfter, tt.body)
			c := kraken.New(kraken.Options{HTTPClient: &http.Client{Transport: src}, Clock: startingAt(now)})

			start := time.Now()
			got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC/USD", TF: marketdata.TF1m, From: now - 10*minute, To: now})
			if err != nil || len(got) != 10 || len(src.requests) != 2 {
				t.Fatalf("%s: History = %d bars, %v after %d requests; want 10 after a retry", tt.name, len(got), err, len(src.requests))
			}
			// Without a Retry-After the wait is a jittered backoff of up to a second.
			if waited := time.Since(start); tt.retryAfter != "" && waited != 3*time.Second || waited > 3*time.Second {
				t.Errorf("%s: waited %v", tt.name, waited)
			}
		})
	}
}

func TestA403PausesEveryRequestToTheHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := t0 + 1000*minute
		src := &source{now: now}
		src.queue(http.StatusForbidden, "", "<html>Access denied</html>")
		c := kraken.New(kraken.Options{HTTPClient: &http.Client{Transport: src}, Clock: startingAt(now)})
		req := marketdata.HistoryRequest{Symbol: "BTC/USD", TF: marketdata.TF1m, From: now - 10*minute, To: now}
		if _, err := c.History(t.Context(), req); err == nil || errors.Is(err, marketdata.ErrRefused) {
			t.Fatalf("History = %v, want an error to retry", err)
		}
		start := time.Now()
		if got, err := c.History(t.Context(), req); err != nil || len(got) != 10 {
			t.Fatalf("History after the block = %d bars, %v", len(got), err)
		}
		if waited := time.Since(start); waited != time.Minute {
			t.Errorf("the next request waited %v, want a minute", waited)
		}
	})
}

func TestALockoutStopsEveryRequestUntilItEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := t0 + 1000*minute
		src := &source{now: now}
		src.queue(http.StatusOK, "", string(fixture(t, "error_lockout.json")))
		c := kraken.New(kraken.Options{HTTPClient: &http.Client{Transport: src}, Clock: startingAt(now)})
		req := marketdata.HistoryRequest{Symbol: "BTC/USD", TF: marketdata.TF1m, From: now - 10*minute, To: now}
		if _, err := c.History(t.Context(), req); !errors.Is(err, marketdata.ErrBanned) {
			t.Fatalf("History = %v, want ErrBanned", err)
		}
		if _, err := c.History(t.Context(), req); !errors.Is(err, marketdata.ErrBanned) || len(src.requests) != 1 {
			t.Fatalf("History during the lockout = %v after %d requests, want ErrBanned without sending", err, len(src.requests))
		}
		time.Sleep(20 * time.Minute)
		if _, err := c.History(t.Context(), req); err != nil {
			t.Fatalf("History after the lockout: %v", err)
		}
	})
}

func TestHistoryMarksOnlyAnUnknownPairOrABadRequestRefused(t *testing.T) {
	for _, tt := range []struct {
		status  int
		body    string
		refused bool
	}{
		{http.StatusOK, string(fixture(t, "error_unknown_pair.json")), true},
		{http.StatusOK, `{"error":["EGeneral:Invalid arguments"]}`, true},
		{http.StatusNotFound, ``, true},
		{http.StatusOK, string(fixture(t, "error_unavailable.json")), false},
		{http.StatusOK, `{"error":["EGeneral:Internal error"]}`, false},
		{http.StatusRequestTimeout, ``, false},
		{http.StatusBadGateway, ``, false},
		{http.StatusOK, `{"error":[],"result":{"BTC/USD":[[1767225600,"NaN","1","1","1","1","1",1]]}}`, false},
		{http.StatusOK, `{"error":[],"result":{"BTC/USD":[[1767225600,"1","1","1","1","1"]]}}`, false},
	} {
		src := &source{}
		src.queue(tt.status, "", tt.body)
		c := newConnector(src, time.UnixMilli(t0+10*minute), "")
		_, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC/USD", TF: marketdata.TF1m, From: t0, To: t0 + minute})
		if err == nil || errors.Is(err, marketdata.ErrRefused) != tt.refused {
			t.Errorf("HTTP %d %s: History error %v, want refused %v", tt.status, tt.body, err, tt.refused)
		}
	}
}

func TestInstrumentsReadPrecisionAndStatusFromAssetPairs(t *testing.T) {
	src := &source{}
	got, err := newConnector(src, time.UnixMilli(t0), "").Instruments(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	instrument := func(symbol, base, quote string, tick, lot float64, status marketdata.InstrumentStatus) marketdata.Instrument {
		return marketdata.Instrument{
			Symbol: symbol, Display: symbol, Kind: marketdata.KindCryptoSpot, Base: base, Quote: quote,
			TickSize: tick, LotSize: lot, Session: "24x7", Timezone: "UTC", Status: status,
		}
	}
	want := []marketdata.Instrument{
		instrument("BTC/USD", "BTC", "USD", 0.1, 1e-8, marketdata.StatusActive),
		instrument("ETH/BTC", "ETH", "BTC", 0.00001, 1e-8, marketdata.StatusActive),
		instrument("OLD/EUR", "OLD", "EUR", 0.0001, 0.01, marketdata.StatusHalted),
	}
	if diff := cmp.Diff(want, got, cmpSorted); diff != "" {
		t.Errorf("instruments (-want +got):\n%s", diff)
	}
	if want := []string{"/0/public/AssetPairs?assetVersion=1"}; !cmp.Equal(want, src.requests) {
		t.Errorf("requests = %q, want %q", src.requests, want)
	}
}

var cmpSorted = cmp.Transformer("sort", func(in []marketdata.Instrument) map[string]marketdata.Instrument {
	m := map[string]marketdata.Instrument{}
	for _, i := range in {
		m[i.Symbol] = i
	}
	return m
})

type sinkFunc func(marketdata.CandleUpdate)

func (f sinkFunc) Candle(u marketdata.CandleUpdate) { f(u) }

// runStream runs Stream until want updates arrive or it returns, then stops it
// and returns the updates and Stream's error.
func runStream(t *testing.T, c *kraken.Connector, subs []marketdata.StreamSub, want int) ([]marketdata.CandleUpdate, error) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	updates := make(chan marketdata.CandleUpdate, 64) // more than any fixture sends
	done := make(chan error, 1)
	go func() {
		done <- c.Stream(ctx, subs, nil, sinkFunc(func(u marketdata.CandleUpdate) { updates <- u }))
	}()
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

func TestStreamClosesABarWhenTheNextOneOpens(t *testing.T) {
	sv := &streamServer{then: fixtureLines(t)}
	url := sv.start(t)
	got, err := runStream(t, newConnector(&source{}, time.UnixMilli(t0), url), []marketdata.StreamSub{btc1m}, 5)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Stream = %v, want context.Canceled", err)
	}
	want := []marketdata.CandleUpdate{
		{Sub: btc1m, T: t0, O: 100, H: 100.5, L: 100, C: 100.5, V: 1.25},
		{Sub: btc1m, T: t0, O: 100, H: 100.5, L: 99.5, C: 99.75, V: 3},
		{Sub: btc1m, T: t0, O: 100, H: 100.5, L: 99.5, C: 100.25, V: 4},
		{Sub: btc1m, T: t0, O: 100, H: 100.5, L: 99.5, C: 100.25, V: 4, Closed: true},
		{Sub: btc1m, T: t0 + minute, O: 100.25, H: 100.25, L: 100.25, C: 100.25, V: 0.1},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("updates (-want +got):\n%s", diff)
	}
	sub := <-sv.got
	if sub.Method != "subscribe" || sub.Params.Channel != "ohlc" || sub.Params.Interval != 1 ||
		!cmp.Equal(sub.Params.Symbol, []string{"BTC/USD"}) || sub.Params.Snapshot == nil || *sub.Params.Snapshot {
		t.Errorf("subscribed with %+v, want ohlc at interval 1 for BTC/USD without a snapshot", sub)
	}
}

func TestStreamIgnoresAPairWithoutTrades(t *testing.T) {
	aca := `{"channel":"ohlc","type":"update","timestamp":"2026-01-01T00:00:12Z","data":[{"symbol":"ACA/USD","open":0,"high":0,"low":0,"close":0,"trades":0,"volume":0,"vwap":0,"interval_begin":"2026-01-01T00:00:00.000000000Z","interval":1,"timestamp":"2026-01-01T00:01:00.000000Z"}]}`
	sv := &streamServer{then: append([][]byte{[]byte(aca)}, fixtureLines(t)...)}
	got, _ := runStream(t, newConnector(&source{}, time.UnixMilli(t0), sv.start(t)), []marketdata.StreamSub{{Symbol: "ACA/USD", TF: marketdata.TF1m}, btc1m}, 1)
	if len(got) != 1 || got[0].Sub != btc1m {
		t.Errorf("first update %+v, want BTC/USD's", got)
	}
}

func TestStreamEndsWhenASubscribeFails(t *testing.T) {
	sv := &streamServer{reply: func(request) string { return string(fixture(t, "subscribe_error.json")) }}
	_, err := runStream(t, newConnector(&source{}, time.UnixMilli(t0), sv.start(t)), []marketdata.StreamSub{{Symbol: "NOPE/USD", TF: marketdata.TF1m}}, 1)
	if err == nil || !strings.Contains(err.Error(), "subscribe NOPE/USD: Currency pair not supported NOPE/USD") {
		t.Errorf("Stream = %v, want Kraken's subscribe error", err)
	}
}

func TestStreamEndsWhenTheServerGoesQuiet(t *testing.T) {
	sv := &streamServer{then: fixtureLines(t)[:4]}
	c := kraken.New(kraken.Options{StreamURL: sv.start(t), SilenceTimeout: 200 * time.Millisecond})
	got, err := runStream(t, c, []marketdata.StreamSub{btc1m}, 2)
	if len(got) != 1 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stream = %d updates, %v; want 1 update, then the read deadline's error", len(got), err)
	}
}

func TestStreamChangesSubscriptionsOnTheOpenConnection(t *testing.T) {
	sv := &streamServer{}
	c := newConnector(&source{}, time.UnixMilli(t0), sv.start(t))
	eth := marketdata.StreamSub{Symbol: "ETH/USD", TF: marketdata.TF1m}
	changes := make(chan []marketdata.StreamSub)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() {
		done <- c.Stream(ctx, []marketdata.StreamSub{btc1m}, changes, sinkFunc(func(marketdata.CandleUpdate) {}))
	}()
	next := func() string {
		t.Helper()
		select {
		case r := <-sv.got:
			return fmt.Sprintf("%s %v %d", r.Method, r.Params.Symbol, r.ReqID)
		case <-time.After(5 * time.Second):
			t.Fatal("no request within 5s")
		}
		return ""
	}
	first := next()
	changes <- []marketdata.StreamSub{btc1m, eth}
	second := next()
	changes <- []marketdata.StreamSub{eth}
	got := []string{first, second, next()}
	if diff := cmp.Diff([]string{"subscribe [BTC/USD] 1", "subscribe [ETH/USD] 2", "unsubscribe [BTC/USD] 3"}, got); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
	if err := c.Stream(t.Context(), []marketdata.StreamSub{{Symbol: "BTC/USD", TF: marketdata.TF5m}}, nil, nil); err == nil {
		t.Error("Stream of a 5m series succeeded; only 1m is streamed")
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Stream = %v, want context.Canceled", err)
	}
}

func TestARefusedConnectionBansTheHostForTenMinutes(t *testing.T) {
	var dials int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		dials++
		http.Error(w, "error code: 1015", http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	clk := clock.NewFake(time.UnixMilli(t0))
	c := kraken.New(kraken.Options{StreamURL: "ws" + strings.TrimPrefix(srv.URL, "http"), Clock: clk})
	if err := c.Stream(t.Context(), []marketdata.StreamSub{btc1m}, nil, nil); err == nil || errors.Is(err, marketdata.ErrBanned) {
		t.Fatalf("Stream = %v, want the refused dial", err)
	}
	if err := c.Stream(t.Context(), []marketdata.StreamSub{btc1m}, nil, nil); !errors.Is(err, marketdata.ErrBanned) || dials != 1 {
		t.Fatalf("Stream during the ban = %v after %d dials, want ErrBanned without dialling", err, dials)
	}
	clk.Advance(10 * time.Minute)
	if err := c.Stream(t.Context(), []marketdata.StreamSub{btc1m}, nil, nil); errors.Is(err, marketdata.ErrBanned) || dials != 2 {
		t.Errorf("Stream after the ban = %v after %d dials, want a new dial", err, dials)
	}
}
