// SPDX-License-Identifier: AGPL-3.0-only

package okx_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/okx"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/pkg/connectortest"
)

const (
	t0     = int64(1_767_225_600_000) // 2026-01-01T00:00:00Z
	minute = int64(60_000)
)

var fixtures = filepath.Join("..", "..", "..", "..", "testdata", "connectors", "okx")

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
	lines := bytes.Split(bytes.TrimSpace(fixture(t, "candle_stream.jsonl")), []byte("\n"))
	// A Windows checkout ends lines with \r\n, which would break "pong".
	for i := range lines {
		lines[i] = bytes.TrimSpace(lines[i])
	}
	return lines
}

// source simulates OKX's REST host: GET /api/v5/market/history-candles over
// a synthetic 1m series of closed bars from t0, newest first, after and
// before both exclusive and limit capped at 300, and the instruments
// fixtures. Queued responses are served first.
type source struct {
	bars int

	mu       sync.Mutex
	queued   []*http.Response
	requests []url.Values
}

func (s *source) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := req.Context().Err(); err != nil {
		return nil, fmt.Errorf("round trip: %w", err)
	}
	q := req.URL.Query()
	s.requests = append(s.requests, q)
	if len(s.queued) > 0 {
		res := s.queued[0]
		s.queued = s.queued[1:]
		return res, nil
	}
	if req.URL.Path == "/api/v5/public/instruments" {
		b, err := os.ReadFile(filepath.Join(fixtures, "instruments_"+strings.ToLower(q.Get("instType"))+".json")) //nolint:gosec // fixture names are constants
		if err != nil {
			return nil, fmt.Errorf("round trip: %w", err)
		}
		return response(http.StatusOK, string(b)), nil
	}
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	limit = min(limit, 300)
	rows := []string{}
	for i := s.bars - 1; i >= 0 && len(rows) < limit; i-- {
		if t := t0 + int64(i)*minute; t < after && t > before {
			rows = append(rows, row(i))
		}
	}
	return response(http.StatusOK, `{"code":"0","msg":"","data":[`+strings.Join(rows, ",")+`]}`), nil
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

// row is bar i in the format of history_candles.json, with made-up prices.
func row(i int) string {
	o := 100 + float64(i%20)/4
	return fmt.Sprintf(`["%d","%.2f","%.2f","%.2f","%.2f","2","%.2f","%.2f","1"]`, t0+int64(i)*minute, o, o+1, o-1, o+0.5, 2*o, 2*o)
}

// later is the bubble's clock moved to 2030, so the 2026 test bars have closed.
type later struct{}

func (later) Now() time.Time { return time.Now().AddDate(30, 0, 0).UTC() }

func newConnector(src http.RoundTripper, streamURL string) *okx.Connector {
	return okx.New(okx.Options{HTTPClient: &http.Client{Transport: src}, StreamURL: streamURL, Clock: clock.NewFake(time.UnixMilli(t0))})
}

type request struct {
	Op   string
	Args []string // channel:instId
}

// streamServer accepts clients, passes on each request it reads, answers
// "ping" with "pong", and once the client has subscribed to every channel in
// want sends then, closing the connection after it if drop is set. A
// subscribe is answered with reply when set.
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
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow() //nolint:errcheck // test server
		var subscribed []string
		for {
			_, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			req := request{Op: string(data)}
			if string(data) == "ping" {
				_ = c.Write(r.Context(), websocket.MessageText, []byte("pong"))
			} else {
				var msg struct {
					Op   string `json:"op"`
					Args []struct {
						Channel string `json:"channel"`
						InstID  string `json:"instId"`
					} `json:"args"`
				}
				if json.Unmarshal(data, &msg) != nil {
					return
				}
				req.Op = msg.Op
				for _, a := range msg.Args {
					req.Args = append(req.Args, a.Channel+":"+a.InstID)
				}
			}
			select {
			case sv.got <- req:
			default:
			}
			if req.Op != "subscribe" {
				continue
			}
			if sv.reply != nil {
				_ = c.Write(r.Context(), websocket.MessageText, sv.reply)
				continue
			}
			subscribed = append(subscribed, req.Args...)
			if !slices.Equal(subscribed, sv.want) {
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

var btc1m = marketdata.StreamSub{Symbol: "BTC-USDT", TF: marketdata.TF1m}

func TestConformance(t *testing.T) {
	connectortest.Run(t, connectortest.Fixture{
		New: func(t *testing.T) marketdata.Connector {
			sv := &streamServer{want: []string{"candle1m:BTC-USDT"}, then: streamLines(t)}
			return newConnector(&source{bars: 1000}, sv.start(t))
		},
		// 700 bars take three requests of at most 300.
		History: marketdata.HistoryRequest{Symbol: "BTC-USDT", TF: marketdata.TF1m, From: t0, To: t0 + 700*minute},
		Empty:   marketdata.HistoryRequest{Symbol: "BTC-USDT", TF: marketdata.TF1m, From: t0 - 100*minute, To: t0},
		Stream:  btc1m,
		Dropped: func(t *testing.T) marketdata.Connector {
			sv := &streamServer{want: []string{"candle1m:BTC-USDT"}, then: streamLines(t)[:3], drop: true}
			return newConnector(&source{}, sv.start(t))
		},
	})
}

func TestHistoryParsesTheFixturesAndLeavesOutTheFormingBar(t *testing.T) {
	src := &source{}
	src.queue(http.StatusOK, string(fixture(t, "history_candles.json")))
	src.queue(http.StatusOK, string(fixture(t, "history_candles_swap.json")))
	c := newConnector(src, "")
	req := marketdata.HistoryRequest{Symbol: "BTC-USDT", TF: marketdata.TF1m, From: t0, To: t0 + 3*minute}

	got, err := c.History(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	qv0, qv1 := 1256.25, 806.0
	want := []marketdata.Candle{
		{TF: marketdata.TF1m, T: t0, O: 100, H: 101.5, L: 99.5, C: 101, V: 12.5, QV: &qv0},
		{TF: marketdata.TF1m, T: t0 + minute, O: 101, H: 102, L: 100.25, C: 100.75, V: 8, QV: &qv1},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("spot (-want +got):\n%s", diff)
	}

	req.Symbol = "BTC-USDT-SWAP"
	got, err = c.History(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	// A swap's volume is volCcy, in base units, not its 1250 contracts.
	if diff := cmp.Diff(want[:1], got); diff != "" {
		t.Errorf("swap (-want +got):\n%s", diff)
	}
	if q := src.requests[0]; q.Get("bar") != "1m" || q.Get("after") != strconv.FormatInt(t0+3*minute, 10) || q.Get("before") != strconv.FormatInt(t0-1, 10) {
		t.Errorf("asked %v, want 1m bars before the range's end and after its start", q)
	}
}

func TestHistoryTakesTheUTCBarsOfADayAndLonger(t *testing.T) {
	src := &source{}
	c := newConnector(src, "")
	for tf, bar := range map[marketdata.Timeframe]string{marketdata.TF1h: "1H", marketdata.TF6h: "6Hutc", marketdata.TF1D: "1Dutc", marketdata.TF1W: "1Wutc", marketdata.TF1M: "1Mutc"} {
		src.requests = nil
		if _, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC-USDT", TF: tf, From: t0, To: t0 + minute}); err != nil {
			t.Fatal(err)
		}
		if got := src.requests[0].Get("bar"); got != bar {
			t.Errorf("%v asked bar %s, want %s", tf, got, bar)
		}
	}
}

func TestHistoryPagesBackFromTheEndOfTheRange(t *testing.T) {
	src := &source{bars: 1000}
	got, err := newConnector(src, "").History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC-USDT", TF: marketdata.TF1m, From: t0, To: t0 + 700*minute})
	if err != nil || len(got) != 700 || got[0].T != t0 || got[699].T != t0+699*minute {
		t.Fatalf("History = %d bars, %v; want the 700 bars oldest first", len(got), err)
	}
	afters := make([]string, 0, len(src.requests))
	for _, q := range src.requests {
		afters = append(afters, q.Get("after"))
	}
	want := []string{strconv.FormatInt(t0+700*minute, 10), strconv.FormatInt(t0+400*minute, 10), strconv.FormatInt(t0+100*minute, 10)}
	if !slices.Equal(afters, want) {
		t.Errorf("afters %v, want %v", afters, want)
	}
}

func TestARateLimitPausesTheHostThenRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &source{bars: 10}
		src.queue(http.StatusOK, string(fixture(t, "error_rate_limit.json")))
		src.queue(http.StatusTooManyRequests, string(fixture(t, "error_rate_limit.json")))
		c := okx.New(okx.Options{HTTPClient: &http.Client{Transport: src}, Clock: later{}})
		start := time.Now()
		got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "BTC-USDT", TF: marketdata.TF1m, From: t0, To: t0 + 10*minute})
		if err != nil || len(got) != 10 || len(src.requests) != 3 {
			t.Fatalf("History = %d bars, %v after %d requests; want 10 after two retries", len(got), err, len(src.requests))
		}
		if waited := time.Since(start); waited > 3*time.Second {
			t.Errorf("waited %v, want at most the 1 s and 2 s backoff ceilings", waited)
		}
	})
}

func TestA403OrCode51155IsARegionBlock(t *testing.T) {
	src := &source{}
	c := newConnector(src, "")
	req := marketdata.HistoryRequest{Symbol: "BTC-USDT", TF: marketdata.TF1m, From: t0, To: t0 + minute}
	src.queue(http.StatusForbidden, "")
	if _, err := c.History(t.Context(), req); !errors.Is(err, marketdata.ErrRegion) || !errors.Is(err, marketdata.ErrRefused) {
		t.Errorf("History = %v, want ErrRegion, which is refused", err)
	}
	src.queue(http.StatusOK, string(fixture(t, "error_region.json")))
	if _, err := c.History(t.Context(), req); !errors.Is(err, marketdata.ErrRegion) {
		t.Errorf("History = %v, want ErrRegion for code 51155", err)
	}
}

func TestAnUnknownInstrumentIsRefused(t *testing.T) {
	src := &source{}
	src.queue(http.StatusBadRequest, `{"code":"51001","msg":"Instrument ID doesn't exist.","data":[]}`)
	_, err := newConnector(src, "").History(t.Context(), marketdata.HistoryRequest{Symbol: "NOPE-USDT", TF: marketdata.TF1m, From: t0, To: t0 + minute})
	if !errors.Is(err, marketdata.ErrRefused) || !strings.Contains(err.Error(), "Instrument ID doesn't exist. (code 51001)") {
		t.Errorf("History = %v, want refused with OKX's message", err)
	}
}

func TestInstrumentsAreSpotPairsAndLinearSwaps(t *testing.T) {
	got, err := newConnector(&source{}, "").Instruments(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []marketdata.Instrument{
		{Symbol: "BTC-USDT", Display: "BTC/USDT", Kind: marketdata.KindCryptoSpot, Base: "BTC", Quote: "USDT", TickSize: 0.1, LotSize: 0.00000001, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusActive},
		{Symbol: "OLD-USDT", Display: "OLD/USDT", Kind: marketdata.KindCryptoSpot, Base: "OLD", Quote: "USDT", TickSize: 0.0001, LotSize: 0.01, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusHalted},
		// 0.01 contracts of 0.01 BTC.
		{Symbol: "BTC-USDT-SWAP", Display: "BTC/USDT perpetual", Kind: marketdata.KindCryptoPerp, Base: "BTC", Quote: "USDT", TickSize: 0.1, LotSize: 0.0001, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusActive},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("instruments, the inverse swap left out (-want +got):\n%s", diff)
	}
}

type sinkFunc func(marketdata.CandleUpdate)

func (f sinkFunc) Candle(u marketdata.CandleUpdate) { f(u) }

// runStream runs Stream until want updates arrive or it returns, then stops it
// and returns the updates and Stream's error.
func runStream(t *testing.T, c *okx.Connector, subs []marketdata.StreamSub, want int) ([]marketdata.CandleUpdate, error) {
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
	eth := marketdata.StreamSub{Symbol: "ETH-USDT-SWAP", TF: marketdata.TF1D}
	sv := &streamServer{want: []string{"candle1Dutc:ETH-USDT-SWAP", "candle1m:BTC-USDT"}, then: streamLines(t)}
	got, err := runStream(t, newConnector(&source{}, sv.start(t)), []marketdata.StreamSub{btc1m, eth}, 4)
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
	if err := newConnector(&source{}, "").Stream(t.Context(), make([]marketdata.StreamSub, 1001), nil, nil); err == nil {
		t.Error("Stream of 1001 subscriptions succeeded")
	}
}

func TestStreamPingsSoAQuietMarketStaysConnected(t *testing.T) {
	sv := &streamServer{want: []string{"candle1m:BTC-USDT"}}
	c := okx.New(okx.Options{StreamURL: sv.start(t), SilenceTimeout: 300 * time.Millisecond, PingInterval: 50 * time.Millisecond})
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

func TestStreamEndsOnAnErrorEvent(t *testing.T) {
	sv := &streamServer{want: []string{"candle1m:BTC-USDT"}, reply: fixture(t, "subscribe_error.json")}
	_, err := runStream(t, newConnector(&source{}, sv.start(t)), []marketdata.StreamSub{btc1m}, 1)
	if err == nil || !strings.Contains(err.Error(), "(code 60018)") {
		t.Errorf("Stream = %v, want OKX's error event", err)
	}
}

func TestStreamEndsWhenTheServerGoesQuiet(t *testing.T) {
	sv := &streamServer{want: []string{"candle1m:BTC-USDT"}, then: streamLines(t)[:3]}
	c := okx.New(okx.Options{StreamURL: sv.start(t), SilenceTimeout: 200 * time.Millisecond})
	got, err := runStream(t, c, []marketdata.StreamSub{btc1m}, 2)
	if len(got) != 1 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stream = %d updates, %v; want 1 update, then the read deadline's error", len(got), err)
	}
}

func TestStreamChangesSubscriptionsOnTheOpenConnection(t *testing.T) {
	sv := &streamServer{want: []string{"candle1m:BTC-USDT"}}
	c := newConnector(&source{}, sv.start(t))
	ctx, stop := context.WithCancel(t.Context())
	changes := make(chan []marketdata.StreamSub, 1)
	done := make(chan error, 1)
	go func() {
		done <- c.Stream(ctx, []marketdata.StreamSub{btc1m}, changes, sinkFunc(func(marketdata.CandleUpdate) {}))
	}()
	if r := <-sv.got; r.Op != "subscribe" {
		t.Fatalf("first request %+v, want the subscribe", r)
	}
	changes <- []marketdata.StreamSub{{Symbol: "ETH-USDT", TF: marketdata.TF1m}}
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
	want := []request{{Op: "unsubscribe", Args: []string{"candle1m:BTC-USDT"}}, {Op: "subscribe", Args: []string{"candle1m:ETH-USDT"}}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

func TestLive(t *testing.T) {
	if os.Getenv("WICKFRAME_TEST_LIVE") == "" {
		t.Skip("WICKFRAME_TEST_LIVE is not set")
	}
	c := okx.New(okx.Options{})
	list, err := c.Instruments(t.Context())
	if errors.Is(err, marketdata.ErrRegion) {
		t.Skipf("OKX refuses this runner's region: %v", err)
	}
	if err != nil {
		t.Fatalf("Instruments: %v", err)
	}
	for _, symbol := range []string{"BTC-USDT", "BTC-USDT-SWAP"} {
		t.Run(symbol, func(t *testing.T) {
			if !slices.ContainsFunc(list, func(in marketdata.Instrument) bool { return in.Symbol == symbol }) {
				t.Fatalf("%d instruments lack %s", len(list), symbol)
			}
			to := time.Now().Truncate(time.Minute).UnixMilli()
			// 700 minutes take three pages.
			from := to - 700*minute
			bars, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: symbol, TF: marketdata.TF1m, From: from, To: to})
			if err != nil || len(bars) != 700 {
				t.Fatalf("History 1m = %d bars, %v; want every minute", len(bars), err)
			}
			for i, b := range bars {
				if b.T != from+int64(i)*minute {
					t.Fatalf("bar %d opens at %v, want %v", i, time.UnixMilli(b.T).UTC(), time.UnixMilli(from+int64(i)*minute).UTC())
				}
			}
			days, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: symbol, TF: marketdata.TF1D, From: to - 30*24*60*minute, To: to})
			if err != nil || len(days) < 29 || len(days) > 30 || days[0].T%(24*60*minute) != 0 {
				t.Fatalf("History 1D = %d bars, %v; want 29 or 30 days from UTC midnight", len(days), err)
			}

			ctx, stop := context.WithTimeout(t.Context(), 2*time.Minute)
			defer stop()
			got := make(chan marketdata.CandleUpdate, 1)
			sub := marketdata.StreamSub{Symbol: symbol, TF: marketdata.TF1m}
			err = c.Stream(ctx, []marketdata.StreamSub{sub}, nil, sinkFunc(func(u marketdata.CandleUpdate) {
				select {
				case got <- u:
					stop()
				default:
				}
			}))
			if len(got) == 0 {
				t.Fatalf("Stream = %v before any update", err)
			}
			t.Logf("%d instruments, %d minutes, %d days; streamed %+v", len(list), len(bars), len(days), <-got)
		})
	}
}
