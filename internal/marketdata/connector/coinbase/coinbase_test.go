// SPDX-License-Identifier: AGPL-3.0-only

package coinbase_test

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
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/coinbase"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/pkg/connectortest"
)

const (
	t0     = int64(1_767_225_600_000) // 2026-01-01T00:00:00Z
	minute = int64(60_000)
)

var fixtures = filepath.Join("..", "..", "..", "..", "testdata", "connectors", "coinbase")

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtures, name)) //nolint:gosec // fixture names are constants
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// source simulates Coinbase's REST host: candles answers with a synthetic 1m
// series of bars bars from t0, newest first, with start and end both
// included, refusing more than 350 at once, as the live endpoint does.
// Queued responses are served first.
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
	s.requests = append(s.requests, req.URL.EscapedPath()+"?"+req.URL.RawQuery)
	if len(s.queued) > 0 {
		res := s.queued[0]
		s.queued = s.queued[1:]
		return res, nil
	}
	if req.URL.Path == "/api/v3/brokerage/market/products" {
		b, err := os.ReadFile(filepath.Join(fixtures, "products.json")) //nolint:gosec // a fixed fixture path
		if err != nil {
			return nil, fmt.Errorf("round trip: %w", err)
		}
		return response(http.StatusOK, string(b)), nil
	}
	q := req.URL.Query()
	start, _ := strconv.ParseInt(q.Get("start"), 10, 64)
	end, _ := strconv.ParseInt(q.Get("end"), 10, 64)
	if (end-start)/60 >= 350 {
		return response(http.StatusBadRequest, `{"error":"INVALID_ARGUMENT","error_details":"start and end argument is invalid - number of candles requested should be less than 350 ","message":"start and end argument is invalid - number of candles requested should be less than 350 "}`), nil
	}
	rows := []string{}
	for i := s.bars - 1; i >= 0; i-- {
		if t := t0/1000 + int64(i)*60; t >= start && t <= end {
			rows = append(rows, row(i))
		}
	}
	return response(http.StatusOK, `{"candles":[`+strings.Join(rows, ",")+`]}`), nil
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
		StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)),
	}
}

// row is bar i in the format of candles.json, with made-up prices.
func row(i int) string {
	o := 100 + float64(i%20)/4
	return fmt.Sprintf(`{"start":"%d","low":"%g","high":"%g","open":"%g","close":"%g","volume":"2"}`, t0/1000+int64(i)*60, o-1, o+1, o, o+0.5)
}

func newConnector(src http.RoundTripper, now time.Time, streamURL string) *coinbase.Connector {
	return coinbase.New(coinbase.Options{HTTPClient: &http.Client{Transport: src}, StreamURL: streamURL, Clock: clock.NewFake(now)})
}

// from is a clock for tests in a bubble: it starts at the given time and
// moves with the bubble's.
type from time.Duration

func startingAt(ms int64) from { return from(time.Until(time.UnixMilli(ms))) }

func (f from) Now() time.Time { return time.Now().Add(time.Duration(f)).UTC() }

type subscription struct {
	Type       string   `json:"type"`
	Channel    string   `json:"channel"`
	ProductIDs []string `json:"product_ids"`
}

// streamServer accepts one client and passes on each message it reads; once
// the client has subscribed to trades it sends then, and closes the
// connection if drop is set.
type streamServer struct {
	then [][]byte
	drop bool
	got  chan subscription
}

func (sv *streamServer) start(t *testing.T) string {
	t.Helper()
	sv.got = make(chan subscription, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow() //nolint:errcheck // test server
		for sent := false; ; {
			_, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var s subscription
			if json.Unmarshal(data, &s) != nil {
				return
			}
			sv.got <- s
			if sent || s.Channel != "market_trades" {
				continue
			}
			sent = true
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
	return bytes.Split(bytes.TrimSpace(fixture(t, "market_trades_stream.jsonl")), []byte("\n"))
}

var btc1m = marketdata.StreamSub{Symbol: "BTC-USD", TF: marketdata.TF1m}

func TestConformance(t *testing.T) {
	now := time.UnixMilli(t0 + 3000*minute)
	connectortest.Run(t, connectortest.Fixture{
		New: func(t *testing.T) marketdata.Connector {
			sv := &streamServer{then: fixtureLines(t)}
			return newConnector(&source{bars: 2500}, now, sv.start(t))
		},
		// 800 bars take three requests of at most 350.
		History: marketdata.HistoryRequest{Symbol: "BTC-USD", TF: marketdata.TF1m, From: t0 + 100*minute, To: t0 + 900*minute},
		Empty:   marketdata.HistoryRequest{Symbol: "BTC-USD", TF: marketdata.TF1m, From: t0 - 100*minute, To: t0},
		Stream:  btc1m,
		Dropped: func(t *testing.T) marketdata.Connector {
			sv := &streamServer{then: fixtureLines(t)[:1], drop: true}
			return newConnector(&source{}, now, sv.start(t))
		},
	})
}

func TestHistoryParsesTheCandlesFixtureOldestFirst(t *testing.T) {
	src := &source{}
	src.queue(http.StatusOK, "", string(fixture(t, "candles.json")))
	c := newConnector(src, time.UnixMilli(t0+10*minute), "")
	got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC-USD", TF: marketdata.TF1m, From: t0, To: t0 + 4*minute})
	if err != nil {
		t.Fatal(err)
	}
	// Minute 2 had no trades, and so has no bar.
	want := []marketdata.Candle{
		{TF: marketdata.TF1m, T: t0, O: 100, H: 101.5, L: 99.5, C: 101, V: 12.5},
		{TF: marketdata.TF1m, T: t0 + minute, O: 101, H: 102, L: 100.25, C: 100.75, V: 8},
		{TF: marketdata.TF1m, T: t0 + 3*minute, O: 100.7, H: 100.9, L: 100.6, C: 100.8, V: 0.25},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("candles (-want +got):\n%s", diff)
	}
	if want := []string{"/api/v3/brokerage/market/products/BTC-USD/candles?end=1767225839&granularity=ONE_MINUTE&start=1767225600"}; !cmp.Equal(want, src.requests) {
		t.Errorf("requests = %q, want %q", src.requests, want)
	}
}

func TestHistoryPagesBackwardsAndLeavesOutTheFormingBar(t *testing.T) {
	src := &source{bars: 2500}
	// Bar 1000 is forming.
	c := newConnector(src, time.UnixMilli(t0+1000*minute+30_000), "")
	got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC-USD", TF: marketdata.TF1m, From: t0 + 200*minute, To: t0 + 2000*minute})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 800 || got[0].T != t0+200*minute || got[799].T != t0+999*minute {
		t.Errorf("History = %d bars from %d, want bars 200 to 999", len(got), got[0].T)
	}
	window := func(from, to int64) string {
		return fmt.Sprintf("/api/v3/brokerage/market/products/BTC-USD/candles?end=%d&granularity=ONE_MINUTE&start=%d", (t0+to*minute)/1000-1, (t0+from*minute)/1000)
	}
	slices.Sort(src.requests)
	if diff := cmp.Diff([]string{window(200, 300), window(300, 650), window(650, 1000)}, src.requests); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

// together holds each request until n have arrived, which requests sent one
// after another never do.
type together struct {
	next    http.RoundTripper
	n       int
	mu      sync.Mutex
	arrived int
	all     chan struct{}
}

func (b *together) RoundTrip(req *http.Request) (*http.Response, error) {
	b.mu.Lock()
	if b.arrived++; b.arrived == b.n {
		close(b.all)
	}
	b.mu.Unlock()
	select {
	case <-b.all:
		return b.next.RoundTrip(req) //nolint:wrapcheck // the source's own errors
	case <-req.Context().Done():
		return nil, fmt.Errorf("round trip: %w", req.Context().Err())
	}
}

func TestHistorySendsItsRequestsTogether(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c := newConnector(&together{next: &source{bars: 2500}, n: 3, all: make(chan struct{})}, time.UnixMilli(t0+1000*minute+30_000), "")
	got, err := c.History(ctx, marketdata.HistoryRequest{Symbol: "BTC-USD", TF: marketdata.TF1m, From: t0 + 200*minute, To: t0 + 1000*minute})
	if err != nil || len(got) != 800 {
		t.Fatalf("History = %d bars, %v; want 800 from three requests at once", len(got), err)
	}
	for i, b := range got {
		if b.T != t0+int64(200+i)*minute {
			t.Fatalf("bar %d opens at %d, want bars 200 to 999 in order", i, b.T)
		}
	}
}

func TestHistoryFailsWhenOneOfItsRequestsFails(t *testing.T) {
	src := &source{bars: 2500}
	src.queue(http.StatusBadRequest, "", string(fixture(t, "error_unknown_product.json")))
	c := newConnector(src, time.UnixMilli(t0+1000*minute+30_000), "")
	if _, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC-USD", TF: marketdata.TF1m, From: t0 + 200*minute, To: t0 + 1000*minute}); !errors.Is(err, marketdata.ErrRefused) {
		t.Errorf("History = %v, want the refusal of one of its requests", err)
	}
}

func TestHistoryOfAnEmptyPageIsEmpty(t *testing.T) {
	src := &source{}
	src.queue(http.StatusOK, "", string(fixture(t, "candles_empty.json")))
	c := newConnector(src, time.UnixMilli(t0+10*minute), "")
	got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC-USD", TF: marketdata.TF1m, From: t0, To: t0 + 5*minute})
	if err != nil || len(got) != 0 {
		t.Errorf("History = %+v, %v; want no bars", got, err)
	}
}

func TestA429PausesTheHostForRetryAfterThenRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &source{bars: 10}
		src.queue(http.StatusTooManyRequests, "3", string(fixture(t, "error_429.json")))
		c := coinbase.New(coinbase.Options{HTTPClient: &http.Client{Transport: src}, Clock: startingAt(t0 + 20*minute)})
		start := time.Now()
		got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC-USD", TF: marketdata.TF1m, From: t0, To: t0 + 10*minute})
		if err != nil || len(got) != 10 || len(src.requests) != 2 {
			t.Fatalf("History = %d bars, %v after %d requests; want 10 after a retry", len(got), err, len(src.requests))
		}
		if waited := time.Since(start); waited != 3*time.Second {
			t.Errorf("waited %v, want the 3s Retry-After", waited)
		}
	})
}

func TestA403PausesEveryRequestToTheHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &source{bars: 10}
		src.queue(http.StatusForbidden, "", "<html>Access denied</html>")
		c := coinbase.New(coinbase.Options{HTTPClient: &http.Client{Transport: src}, Clock: startingAt(t0 + 20*minute)})
		req := marketdata.HistoryRequest{Symbol: "BTC-USD", TF: marketdata.TF1m, From: t0, To: t0 + 10*minute}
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

func TestHistoryMarksOnlyAClientErrorRefused(t *testing.T) {
	for _, tt := range []struct {
		status  int
		body    string
		refused bool
	}{
		{http.StatusBadRequest, string(fixture(t, "error_unknown_product.json")), true},
		{http.StatusNotFound, `{"error":"NOT_FOUND","error_details":"product not found","message":"product not found"}`, true},
		{http.StatusRequestTimeout, ``, false},
		{http.StatusInternalServerError, ``, false},
		{http.StatusServiceUnavailable, `{"error":"UNAVAILABLE","message":"unavailable"}`, false},
		{http.StatusOK, `{"candles":[{"start":"1767225600","low":"NaN","high":"1","open":"1","close":"1","volume":"1"}]}`, false},
		{http.StatusOK, `{"candles":[{"start":"soon","low":"1","high":"1","open":"1","close":"1","volume":"1"}]}`, false},
	} {
		src := &source{}
		src.queue(tt.status, "", tt.body)
		c := newConnector(src, time.UnixMilli(t0+10*minute), "")
		_, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC-USD", TF: marketdata.TF1m, From: t0, To: t0 + minute})
		if err == nil || errors.Is(err, marketdata.ErrRefused) != tt.refused {
			t.Errorf("HTTP %d %s: History error %v, want refused %v", tt.status, tt.body, err, tt.refused)
		}
	}
}

func TestInstrumentsReadPrecisionAndStatusFromProducts(t *testing.T) {
	src := &source{}
	got, err := newConnector(src, time.UnixMilli(t0), "").Instruments(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	instrument := func(symbol, base, quote string, tick, lot float64, status marketdata.InstrumentStatus) marketdata.Instrument {
		return marketdata.Instrument{
			Symbol: symbol, Display: base + "/" + quote, Kind: marketdata.KindCryptoSpot, Base: base, Quote: quote,
			TickSize: tick, LotSize: lot, Session: "24x7", Timezone: "UTC", Status: status,
		}
	}
	want := []marketdata.Instrument{
		instrument("BTC-USD", "BTC", "USD", 0.01, 1e-8, marketdata.StatusActive),
		instrument("ETH-BTC", "ETH", "BTC", 0.00001, 1e-8, marketdata.StatusHalted),
		instrument("OLD-USD", "OLD", "USD", 0.0001, 0.1, marketdata.StatusDelisted),
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("instruments (-want +got):\n%s", diff)
	}
	if want := []string{"/api/v3/brokerage/market/products?product_type=SPOT"}; !cmp.Equal(want, src.requests) {
		t.Errorf("requests = %q, want %q", src.requests, want)
	}
}

type sinkFunc func(marketdata.CandleUpdate)

func (f sinkFunc) Candle(u marketdata.CandleUpdate) { f(u) }

// runStream runs Stream until want updates arrive or it returns, then stops it
// and returns the updates and Stream's error.
func runStream(t *testing.T, c *coinbase.Connector, want int) ([]marketdata.CandleUpdate, error) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	updates := make(chan marketdata.CandleUpdate, 64) // more than any fixture sends
	done := make(chan error, 1)
	go func() {
		done <- c.Stream(ctx, []marketdata.StreamSub{btc1m}, nil, sinkFunc(func(u marketdata.CandleUpdate) { updates <- u }))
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

func TestStreamBuildsMinutesFromTradesSeenFromTheirStart(t *testing.T) {
	sv := &streamServer{then: fixtureLines(t)}
	got, err := runStream(t, newConnector(&source{}, time.UnixMilli(t0), sv.start(t)), 5)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Stream = %v, want context.Canceled", err)
	}
	// The snapshot starts 48 s into minute 0, so that minute is not sent;
	// minute 1 takes a trade that arrives within the grace, closes at the
	// heartbeat 2 s after its end, and ignores the trade that arrives after.
	want := []marketdata.CandleUpdate{
		{Sub: btc1m, T: t0 + minute, O: 101, H: 101.5, L: 101, C: 101.5, V: 2.5},
		{Sub: btc1m, T: t0 + minute, O: 101, H: 101.5, L: 99.5, C: 99.5, V: 2.75},
		{Sub: btc1m, T: t0 + minute, O: 101, H: 101.5, L: 99.5, C: 100, V: 3},
		{Sub: btc1m, T: t0 + minute, O: 101, H: 101.5, L: 99.5, C: 100, V: 3, Closed: true},
		{Sub: btc1m, T: t0 + 2*minute, O: 99.75, H: 99.75, L: 99.75, C: 99.75, V: 1},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("updates (-want +got):\n%s", diff)
	}
	subs := []subscription{<-sv.got, <-sv.got}
	if diff := cmp.Diff([]subscription{
		{Type: "subscribe", Channel: "heartbeats"},
		{Type: "subscribe", Channel: "market_trades", ProductIDs: []string{"BTC-USD"}},
	}, subs); diff != "" {
		t.Errorf("subscriptions (-want +got):\n%s", diff)
	}
}

func TestStreamClosesAMinuteWhenALaterTradeArrives(t *testing.T) {
	lines := fixtureLines(t)
	// Without the heartbeats, minute 1 closes on the trade in minute 2.
	sv := &streamServer{then: [][]byte{
		lines[0], lines[1], []byte(strings.Replace(string(lines[3]), `"sequence_num":3`, `"sequence_num":2`, 1)),
		[]byte(strings.Replace(string(lines[9]), `"sequence_num":9`, `"sequence_num":3`, 1)),
	}}
	got, _ := runStream(t, newConnector(&source{}, time.UnixMilli(t0), sv.start(t)), 3)
	if len(got) != 3 || !got[1].Closed || got[1].T != t0+minute || got[2].T != t0+2*minute {
		t.Errorf("updates = %+v, want minute 1 forming, closed, then minute 2", got)
	}
}

func TestStreamEndsWhenMessagesAreLost(t *testing.T) {
	lines := fixtureLines(t)
	sv := &streamServer{then: [][]byte{lines[0], lines[1], lines[3]}} // 2 is missing
	_, err := runStream(t, newConnector(&source{}, time.UnixMilli(t0), sv.start(t)), 1)
	if err == nil || !strings.Contains(err.Error(), "message 3 after 1") {
		t.Errorf("Stream = %v, want the sequence gap", err)
	}
}

func TestStreamEndsOnAnErrorMessage(t *testing.T) {
	sv := &streamServer{then: [][]byte{[]byte(`{"type":"error","message":"failure to subscribe"}`)}}
	_, err := runStream(t, newConnector(&source{}, time.UnixMilli(t0), sv.start(t)), 1)
	if err == nil || !strings.Contains(err.Error(), "failure to subscribe") {
		t.Errorf("Stream = %v, want Coinbase's error", err)
	}
}

func TestStreamEndsWhenTheServerGoesQuiet(t *testing.T) {
	sv := &streamServer{then: fixtureLines(t)[:4]}
	// Longer than the pause between the two subscriptions.
	c := coinbase.New(coinbase.Options{StreamURL: sv.start(t), SilenceTimeout: 500 * time.Millisecond})
	got, err := runStream(t, c, 2)
	if len(got) != 1 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stream = %d updates, %v; want 1 update, then the read deadline's error", len(got), err)
	}
}

func TestStreamChangesSubscriptionsOnTheOpenConnection(t *testing.T) {
	sv := &streamServer{}
	c := newConnector(&source{}, time.UnixMilli(t0), sv.start(t))
	eth := marketdata.StreamSub{Symbol: "ETH-USD", TF: marketdata.TF1m}
	changes := make(chan []marketdata.StreamSub)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() {
		done <- c.Stream(ctx, []marketdata.StreamSub{btc1m}, changes, sinkFunc(func(marketdata.CandleUpdate) {}))
	}()
	next := func() subscription {
		t.Helper()
		select {
		case s := <-sv.got:
			return s
		case <-time.After(5 * time.Second):
			t.Fatal("no message within 5s")
		}
		return subscription{}
	}
	first, second := next(), next()
	changes <- []marketdata.StreamSub{btc1m, eth}
	third := next()
	changes <- []marketdata.StreamSub{eth}
	want := []subscription{
		{Type: "subscribe", Channel: "heartbeats"},
		{Type: "subscribe", Channel: "market_trades", ProductIDs: []string{"BTC-USD"}},
		{Type: "subscribe", Channel: "market_trades", ProductIDs: []string{"ETH-USD"}},
		{Type: "unsubscribe", Channel: "market_trades", ProductIDs: []string{"BTC-USD"}},
	}
	if diff := cmp.Diff(want, []subscription{first, second, third, next()}); diff != "" {
		t.Errorf("messages (-want +got):\n%s", diff)
	}
	if err := c.Stream(t.Context(), []marketdata.StreamSub{{Symbol: "BTC-USD", TF: marketdata.TF5m}}, nil, nil); err == nil {
		t.Error("Stream of a 5m series succeeded; only 1m is streamed")
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Stream = %v, want context.Canceled", err)
	}
}
