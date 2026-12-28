// SPDX-License-Identifier: AGPL-3.0-only

package alpaca_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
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

	"github.com/amanuelmr/wickframe/internal/bus"

	"github.com/coder/websocket"
	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/alpaca"
	"github.com/amanuelmr/wickframe/internal/marketdata/session"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/pkg/connectortest"
)

const minute = int64(60_000)

var fixtures = filepath.Join("..", "..", "..", "..", "testdata", "connectors", "alpaca")

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtures, name)) //nolint:gosec // fixture names are constants
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// source simulates Alpaca's REST hosts: assets from the fixture, and a 1Min
// bar at every minute from 04:00 to 20:00 New York, served from start to end
// in pages of 100. Queued responses are served first.
type source struct {
	mu       sync.Mutex
	queued   []*http.Response
	requests []*http.Request
}

func (s *source) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := req.Context().Err(); err != nil {
		return nil, fmt.Errorf("round trip: %w", err)
	}
	s.requests = append(s.requests, req)
	if len(s.queued) > 0 {
		res := s.queued[0]
		s.queued = s.queued[1:]
		return res, nil
	}
	if req.URL.Path == "/v2/assets" {
		b, err := os.ReadFile(filepath.Join(fixtures, "assets.json")) //nolint:gosec // a fixed fixture path
		if err != nil {
			return nil, fmt.Errorf("round trip: %w", err)
		}
		return response(http.StatusOK, string(b)), nil
	}
	q := req.URL.Query()
	start, _ := time.Parse(time.RFC3339, q.Get("start"))
	end, _ := time.Parse(time.RFC3339, q.Get("end"))
	skip, _ := strconv.Atoi(q.Get("page_token"))
	var rows []string
	next := "null"
	for t := start.Truncate(time.Minute); !t.After(end); t = t.Add(time.Minute) {
		if ny := t.In(newYork); ny.Hour() < 4 || ny.Hour() >= 20 {
			continue
		}
		if skip > 0 {
			skip--
			continue
		}
		if len(rows) == 100 {
			next = strconv.Quote(strconv.Itoa(len(rows) + mustAtoi(q.Get("page_token"))))
			break
		}
		rows = append(rows, row(t))
	}
	return response(http.StatusOK, fmt.Sprintf(`{"bars":{"AAPL":[%s]},"next_page_token":%s}`, strings.Join(rows, ","), next)), nil
}

func mustAtoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

var newYork, _ = time.LoadLocation("America/New_York")

func (s *source) queue(status int, header http.Header, body string) {
	res := response(status, body) //nolint:bodyclose // the client under test closes it
	for k, v := range header {
		res.Header[k] = v
	}
	s.queued = append(s.queued, res) //nolint:bodyclose // the client under test closes it
}

func response(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status, Header: http.Header{"Content-Type": {"application/json; charset=UTF-8"}},
		Body: io.NopCloser(strings.NewReader(body)),
	}
}

// row is the bar opening at t in the format of bars_daily.json, with
// made-up prices.
func row(t time.Time) string {
	o := 250 + float64(t.Unix()/60%20)/4
	return fmt.Sprintf(`{"t":%q,"o":%.2f,"h":%.2f,"l":%.2f,"c":%.2f,"v":%d,"n":%d,"vw":%.2f}`,
		t.UTC().Format(time.RFC3339), o, o+1, o-1, o+0.5, 100+t.Unix()/60%50, 1+t.Unix()/60%30, o)
}

func newConnector(src http.RoundTripper, clk clock.Clock, o alpaca.Options) *alpaca.Connector {
	o.HTTPClient, o.Clock, o.Key, o.Secret = &http.Client{Transport: src}, clk, "PKTESTKEY0000000", "test-secret-0000"
	return alpaca.New(o)
}

type request struct {
	Action      string   `json:"action"`
	Key         string   `json:"key"`
	Secret      string   `json:"secret"`
	Bars        []string `json:"bars"`
	UpdatedBars []string `json:"updatedBars"`
	DailyBars   []string `json:"dailyBars"`
}

// streamServer accepts clients at /iex: it welcomes each, answers its auth
// with authReply or success, and passes on each request it reads. Once the
// client has subscribed it sends then, and closes the connection if drop is
// set; a subscribe is answered with subReply when set.
type streamServer struct {
	then      [][]byte
	authReply string
	subReply  string
	drop      bool
	got       chan request
}

func (sv *streamServer) start(t *testing.T) string {
	t.Helper()
	sv.got = make(chan request, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/iex" {
			http.NotFound(w, r)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow() //nolint:errcheck // test server
		ctx := r.Context()
		write := func(s string) bool { return c.Write(ctx, websocket.MessageText, []byte(s)) == nil }
		if !write(`[{"T":"success","msg":"connected"}]`) {
			return
		}
		for subscribed := false; ; {
			_, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var req request
			if json.Unmarshal(data, &req) != nil {
				return
			}
			sv.got <- req
			switch {
			case req.Action == "auth" && sv.authReply != "":
				write(sv.authReply)
				return
			case req.Action == "auth":
				write(`[{"T":"success","msg":"authenticated"}]`)
			case req.Action == "subscribe" && sv.subReply != "":
				write(sv.subReply)
			case req.Action == "subscribe" && !subscribed:
				subscribed = true
				for _, m := range sv.then {
					if !write(string(m)) {
						return
					}
				}
				if sv.drop {
					return
				}
			}
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/v2"
}

func lines(t *testing.T, name string) [][]byte {
	t.Helper()
	return bytes.Split(bytes.TrimSpace(fixture(t, name)), []byte("\n"))
}

var aaplDay = marketdata.StreamSub{Symbol: "AAPL", TF: marketdata.TF1D}

func TestConformance(t *testing.T) {
	now := at(t, "2026-12-23T21:30:00Z")
	open := at(t, "2026-12-23T14:30:00Z").UnixMilli()
	connectortest.Run(t, connectortest.Fixture{
		New: func(t *testing.T) marketdata.Connector {
			sv := &streamServer{then: lines(t, "stream.jsonl")}
			return newConnector(&source{}, clock.NewFake(now), alpaca.Options{StreamURL: sv.start(t)})
		},
		History: marketdata.HistoryRequest{Symbol: "AAPL", TF: marketdata.TF1m, From: open, To: open + 300*minute},
		// Christmas Day.
		Empty:  marketdata.HistoryRequest{Symbol: "AAPL", TF: marketdata.TF1m, From: open + 2*1440*minute, To: open + 2*1440*minute + 60*minute},
		Stream: aaplDay,
		Dropped: func(t *testing.T) marketdata.Connector {
			sv := &streamServer{then: lines(t, "stream.jsonl")[:2], drop: true}
			return newConnector(&source{}, clock.NewFake(now), alpaca.Options{StreamURL: sv.start(t)})
		},
	})
}

func TestHistorySendsTheKeyAndAsksForRawIEXBarsWithInclusiveEnds(t *testing.T) {
	src := &source{}
	c := newConnector(src, clock.NewFake(at(t, "2026-12-23T21:30:00Z")), alpaca.Options{})
	from := at(t, "2026-12-23T14:30:00Z")
	if _, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "AAPL", TF: marketdata.TF5m, From: from.UnixMilli(), To: from.Add(time.Hour).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	req := src.requests[0]
	if req.Host != "data.alpaca.markets" || req.URL.Path != "/v2/stocks/bars" {
		t.Errorf("asked %s%s, want data.alpaca.markets/v2/stocks/bars", req.Host, req.URL.Path)
	}
	if req.Header.Get("APCA-API-KEY-ID") != "PKTESTKEY0000000" || req.Header.Get("APCA-API-SECRET-KEY") != "test-secret-0000" {
		t.Errorf("headers %v lack the key", req.Header)
	}
	want := "adjustment=raw&end=2026-12-23T15%3A29%3A59Z&feed=iex&limit=10000&sort=asc&start=2026-12-23T14%3A30%3A00Z&symbols=AAPL&timeframe=5Min"
	if got := req.URL.RawQuery; got != want {
		t.Errorf("query %s, want %s", got, want)
	}
}

func TestHistoryKeepsExtendedHoursOnlyWhenTurnedOn(t *testing.T) {
	clk := clock.NewFake(at(t, "2026-12-23T21:30:00Z"))
	req := marketdata.HistoryRequest{Symbol: "AAPL", TF: marketdata.TF1m, From: at(t, "2026-12-23T14:00:00Z").UnixMilli(), To: at(t, "2026-12-23T15:00:00Z").UnixMilli()}
	for extended, want := range map[bool]string{false: "2026-12-23T14:30:00Z", true: "2026-12-23T14:00:00Z"} {
		got, err := newConnector(&source{}, clk, alpaca.Options{Extended: extended}).History(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if first := time.UnixMilli(got[0].T).UTC().Format(time.RFC3339); first != want {
			t.Errorf("extended %v: the first bar opens at %s, want %s", extended, first, want)
		}
	}
}

func TestHistoryLabelsDaysByTradingDateAndLeavesOutTheDayStillTrading(t *testing.T) {
	src := &source{}
	src.queue(http.StatusOK, nil, string(fixture(t, "bars_daily.json")))
	c := newConnector(src, clock.NewFake(at(t, "2026-12-23T20:30:00Z")), alpaca.Options{})
	got, err := c.History(t.Context(), marketdata.HistoryRequest{
		Symbol: "AAPL", TF: marketdata.TF1D, From: at(t, "2026-12-21T00:00:00Z").UnixMilli(), To: at(t, "2026-12-24T00:00:00Z").UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	days := make([]string, 0, len(got))
	for _, c := range got {
		days = append(days, time.UnixMilli(c.T).UTC().Format(time.RFC3339))
	}
	if want := []string{"2026-12-21T00:00:00Z", "2026-12-22T00:00:00Z"}; !slices.Equal(days, want) {
		t.Errorf("days %v, want %v", days, want)
	}
	if q := src.requests[0].URL.Query(); q.Get("start") != "2026-12-21T00:00:00Z" || q.Get("end") != "2026-12-23T23:59:59Z" {
		t.Errorf("asked from %s to %s, want the 21st to the end of the 23rd", q.Get("start"), q.Get("end"))
	}
}

func TestARateLimitPausesTheHostUntilItResetsThenRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &source{}
		src.queue(http.StatusTooManyRequests, http.Header{"X-Ratelimit-Reset": {strconv.FormatInt(time.Now().Add(20*time.Second).Unix(), 10)}}, `{"message":"too many requests."}`)
		c := newConnector(src, from(0), alpaca.Options{})
		start := time.Now()
		if _, err := c.Instruments(t.Context()); err != nil {
			t.Fatal(err)
		}
		if waited := time.Since(start); waited != 20*time.Second {
			t.Errorf("retried after %v, want 20s", waited)
		}
		if len(src.requests) != 2 {
			t.Errorf("%d requests, want 2", len(src.requests))
		}
	})
}

func TestAWrongKeyOrAnUncoveredFeedIsRefused(t *testing.T) {
	for status, want := range map[int]string{http.StatusUnauthorized: "API key", http.StatusForbidden: "plan"} {
		src := &source{}
		src.queue(status, nil, `{"message":"forbidden."}`)
		_, err := newConnector(src, clock.NewFake(time.UnixMilli(0)), alpaca.Options{Feed: "sip"}).History(t.Context(), marketdata.HistoryRequest{Symbol: "AAPL", TF: marketdata.TF1m, From: 0, To: minute})
		if !errors.Is(err, marketdata.ErrRefused) || !strings.Contains(err.Error(), want) {
			t.Errorf("HTTP %d: %v, want a refusal naming the %s", status, err, want)
		}
	}
}

func TestInstrumentsAreTheTradableAssetsOffOTCOnTheKeysAccount(t *testing.T) {
	for live, host := range map[bool]string{false: "paper-api.alpaca.markets", true: "api.alpaca.markets"} {
		src := &source{}
		list, err := newConnector(src, clock.NewFake(time.UnixMilli(0)), alpaca.Options{Live: live}).Instruments(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got := src.requests[0].Host + src.requests[0].URL.RequestURI(); got != host+"/v2/assets?asset_class=us_equity&status=active" {
			t.Errorf("live %v: asked %s", live, got)
		}
		want := []marketdata.Instrument{
			{Symbol: "AAPL", Display: "AAPL", Kind: marketdata.KindEquity, Base: "AAPL", Quote: "USD", TickSize: 0.01, LotSize: 1, Session: "us_equities", Timezone: "America/New_York", Status: marketdata.StatusActive},
			{Symbol: "SPY", Display: "SPY", Kind: marketdata.KindEquity, Base: "SPY", Quote: "USD", TickSize: 0.01, LotSize: 1, Session: "us_equities", Timezone: "America/New_York", Status: marketdata.StatusActive},
			{Symbol: "BRK.B", Display: "BRK.B", Kind: marketdata.KindEquity, Base: "BRK.B", Quote: "USD", TickSize: 0.01, LotSize: 1, Session: "us_equities", Timezone: "America/New_York", Status: marketdata.StatusActive},
		}
		if diff := cmp.Diff(want, list); diff != "" {
			t.Errorf("live %v: instruments (-want +got):\n%s", live, diff)
		}
	}
	list, _ := newConnector(&source{}, clock.NewFake(time.UnixMilli(0)), alpaca.Options{Extended: true}).Instruments(t.Context())
	if list[0].Session != "us_equities_extended" {
		t.Errorf("with extended hours the session is %q", list[0].Session)
	}
}

func TestSettingsChooseTheFeedAccountAndHours(t *testing.T) {
	o, err := alpaca.FromSettings(map[string]string{"feed": "sip", "account": "live", "extendedHours": "on"}, map[string]string{"apiKey": "k", "apiSecret": "s"})
	if err != nil || o.Feed != "sip" || !o.Live || !o.Extended || o.Key != "k" || o.Secret != "s" {
		t.Errorf("FromSettings = %+v, %v", o, err)
	}
	for _, bad := range []map[string]string{{"feed": "otc"}, {"account": "demo"}, {"extendedHours": "yes"}} {
		if _, err := alpaca.FromSettings(bad, nil); err == nil {
			t.Errorf("FromSettings(%v) took it", bad)
		}
	}
}

type sink chan marketdata.CandleUpdate

func (s sink) Candle(u marketdata.CandleUpdate) { s <- u }

func next(t *testing.T, updates sink, done <-chan error) marketdata.CandleUpdate {
	t.Helper()
	select {
	case u := <-updates:
		return u
	case err := <-done:
		t.Fatalf("Stream returned %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("no update within 5s")
	}
	return marketdata.CandleUpdate{}
}

func TestStreamAuthenticatesThenSubscribesToEachSeriesChannel(t *testing.T) {
	sv := &streamServer{}
	c := newConnector(&source{}, clock.NewFake(time.UnixMilli(0)), alpaca.Options{StreamURL: sv.start(t)})
	done := make(chan error, 1)
	go func() {
		done <- c.Stream(t.Context(), []marketdata.StreamSub{aaplDay, {Symbol: "SPY", TF: marketdata.TF1m}}, nil, make(sink, 10))
	}()
	got := []request{<-sv.got, <-sv.got}
	want := []request{
		{Action: "auth", Key: "PKTESTKEY0000000", Secret: "test-secret-0000"},
		{Action: "subscribe", Bars: []string{"SPY"}, UpdatedBars: []string{"SPY"}, DailyBars: []string{"AAPL"}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

func TestStreamSendsMinutesOfTheSessionClosedAndTheirUpdatesAsCorrections(t *testing.T) {
	sv := &streamServer{then: lines(t, "stream_minutes.jsonl")}
	c := newConnector(&source{}, clock.NewFake(time.UnixMilli(0)), alpaca.Options{StreamURL: sv.start(t)})
	updates, done := make(sink), make(chan error, 1)
	go func() {
		done <- c.Stream(t.Context(), []marketdata.StreamSub{{Symbol: "AAPL", TF: marketdata.TF1m}}, nil, updates)
	}()
	got := make([]string, 0, 3)
	for range 3 {
		u := next(t, updates, done)
		got = append(got, fmt.Sprintf("%s closed %v rev %d c %v", time.UnixMilli(u.T).UTC().Format("15:04"), u.Closed, u.Rev, u.C))
	}
	want := []string{"14:30 closed true rev 0 c 252.8", "14:30 closed true rev 1 c 252.7", "14:31 closed true rev 0 c 252.9"}
	if !slices.Equal(got, want) {
		t.Errorf("updates %q, want %q, without the pre-market minute", got, want)
	}
}

// from is a clock for tests in a bubble: it starts at the given time and
// moves with the bubble's.
type from time.Duration

func (f from) Now() time.Time { return time.Now().Add(time.Duration(f)).UTC() }

func TestStreamClosesADayAMinuteAfterItsSession(t *testing.T) {
	sv := &streamServer{then: lines(t, "stream.jsonl")[:3]}
	// The 22nd's session closes at 21:00 UTC.
	clk := from(time.Until(at(t, "2026-12-22T21:00:59.5Z")))
	c := newConnector(&source{}, clk, alpaca.Options{StreamURL: sv.start(t), Tick: 100 * time.Millisecond})
	updates, done := make(sink), make(chan error, 1)
	go func() { done <- c.Stream(t.Context(), []marketdata.StreamSub{aaplDay}, nil, updates) }()
	for range 2 {
		if u := next(t, updates, done); u.Closed {
			t.Fatalf("update %+v is closed before the session ended", u)
		}
	}
	u := next(t, updates, done)
	if !u.Closed || u.T != at(t, "2026-12-22T00:00:00Z").UnixMilli() || u.C != 253.1 {
		t.Errorf("update %+v, want the 22nd closed at 253.1", u)
	}
	if now := clk.Now(); now.Before(at(t, "2026-12-22T21:01:00Z")) {
		t.Errorf("closed at %v, before a minute after the session", now)
	}
}

func TestStreamRefusesAWrongKey(t *testing.T) {
	sv := &streamServer{authReply: string(fixture(t, "error_auth.json"))}
	err := newConnector(&source{}, clock.NewFake(time.UnixMilli(0)), alpaca.Options{StreamURL: sv.start(t)}).
		Stream(t.Context(), []marketdata.StreamSub{aaplDay}, nil, make(sink, 10))
	if !errors.Is(err, marketdata.ErrRefused) || !strings.Contains(err.Error(), "API key") {
		t.Errorf("Stream = %v, want a refusal of the key", err)
	}
}

func TestStreamExplainsThePlansSymbolLimit(t *testing.T) {
	sv := &streamServer{subReply: string(fixture(t, "error_symbol_limit.json"))}
	err := newConnector(&source{}, clock.NewFake(time.UnixMilli(0)), alpaca.Options{StreamURL: sv.start(t)}).
		Stream(t.Context(), []marketdata.StreamSub{aaplDay}, nil, make(sink, 10))
	if err == nil || !strings.Contains(err.Error(), "30 on the free plan") {
		t.Errorf("Stream = %v, want the symbol limit explained", err)
	}
}

func TestStreamChangesSubscriptionsOnTheOpenConnection(t *testing.T) {
	sv := &streamServer{}
	c := newConnector(&source{}, clock.NewFake(time.UnixMilli(0)), alpaca.Options{StreamURL: sv.start(t)})
	changes := make(chan []marketdata.StreamSub)
	go func() { _ = c.Stream(t.Context(), []marketdata.StreamSub{aaplDay}, changes, make(sink, 10)) }()
	<-sv.got
	<-sv.got
	changes <- []marketdata.StreamSub{{Symbol: "SPY", TF: marketdata.TF1m}}
	got := []request{<-sv.got, <-sv.got}
	want := []request{
		{Action: "unsubscribe", Bars: []string{}, UpdatedBars: []string{}, DailyBars: []string{"AAPL"}},
		{Action: "subscribe", Bars: []string{"SPY"}, UpdatedBars: []string{"SPY"}, DailyBars: []string{}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

// TestLive asks Alpaca itself, when WICKFRAME_TEST_ALPACA_KEY and
// WICKFRAME_TEST_ALPACA_SECRET hold a paper account's key. It sends five
// requests and opens one connection.
func TestCorporateActionsAreTheSplitsAndCashDividends_FRDATA12(t *testing.T) {
	src := &source{}
	src.queue(http.StatusOK, nil, `{"corporate_actions":{"cash_dividends":[]},"next_page_token":"p2"}`)
	src.queue(http.StatusOK, nil, string(fixture(t, "corporate_actions.json")))
	c := newConnector(src, clock.NewFake(at(t, "2026-12-23T21:30:00Z")), alpaca.Options{})
	got, err := c.CorporateActions(t.Context(), "AAPL")
	if err != nil {
		t.Fatal(err)
	}
	want := []marketdata.CorporateAction{
		{ExDate: "2020-08-31", Kind: marketdata.Split, Value: 4},
		{ExDate: "2023-03-01", Kind: marketdata.Split, Value: 0.1},
		{ExDate: "2020-08-07", Kind: marketdata.Dividend, Value: 0.205},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("actions (-want +got):\n%s", diff)
	}
	first, second := src.requests[0], src.requests[1]
	if first.URL.Path != "/v1/corporate-actions" || first.Header.Get("APCA-API-KEY-ID") == "" {
		t.Errorf("asked %s with %v, want /v1/corporate-actions with the key", first.URL.Path, first.Header)
	}
	wantQuery := "end=2027-12-23&limit=1000&sort=asc&start=1990-01-01&symbols=AAPL&types=forward_split%2Creverse_split%2Ccash_dividend"
	if first.URL.RawQuery != wantQuery || second.URL.Query().Get("page_token") != "p2" {
		t.Errorf("queries %s and %s, want %s, then the next page", first.URL.RawQuery, second.URL.RawQuery, wantQuery)
	}
}

func TestLive(t *testing.T) {
	key, secret := os.Getenv("WICKFRAME_TEST_ALPACA_KEY"), os.Getenv("WICKFRAME_TEST_ALPACA_SECRET")
	if key == "" || secret == "" {
		t.Skip("WICKFRAME_TEST_ALPACA_KEY and WICKFRAME_TEST_ALPACA_SECRET are not set")
	}
	cal, _ := session.Lookup(session.USEquities)
	c := alpaca.New(alpaca.Options{Key: key, Secret: secret})
	list, err := c.Instruments(t.Context())
	if err != nil || len(list) < 1000 {
		t.Fatalf("Instruments = %d, %v", len(list), err)
	}
	now := time.Now()
	from := now.AddDate(0, 0, -70).UTC().Truncate(24 * time.Hour).UnixMilli()

	// AAPL trades on IEX every minute of the session, so 70 days are more
	// than one page of 10,000 bars.
	minutes, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "AAPL", TF: marketdata.TF1m, From: from, To: now.UnixMilli()})
	if err != nil || len(minutes) <= 10_000 {
		t.Fatalf("History 1m = %d bars, %v, want more than a page", len(minutes), err)
	}
	type span struct{ first, last time.Time }
	sessions := map[time.Time]*span{}
	for i, m := range minutes {
		bt := time.UnixMilli(m.T).In(cal.Zone)
		if i > 0 && m.T <= minutes[i-1].T || m.T%minute != 0 || !cal.Open(bt) {
			t.Fatalf("minute %d at %v is out of order or not a whole minute of the session", i, bt)
		}
		y, mo, d := bt.Date()
		day := time.Date(y, mo, d, 0, 0, 0, 0, time.UTC)
		if sessions[day] == nil {
			sessions[day] = &span{first: bt}
		}
		sessions[day].last = bt
	}
	for day, s := range sessions {
		h, _ := cal.Day(day.Date())
		// A session still trading has neither all its minutes nor its daily bar.
		if h.Close.After(now) {
			delete(sessions, day)
			continue
		}
		if !s.first.Equal(h.Open) || !s.last.Equal(h.Close.Add(-time.Minute)) {
			t.Errorf("%s has minutes from %v to %v, want the session's %v to %v", day.Format(time.DateOnly), s.first, s.last, h.Open, h.Close)
		}
	}

	days, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "AAPL", TF: marketdata.TF1D, From: from, To: now.UnixMilli()})
	if err != nil {
		t.Fatalf("History 1D: %v", err)
	}
	labels := make([]time.Time, 0, len(days))
	for _, d := range days {
		labels = append(labels, time.UnixMilli(d.T).UTC())
	}
	dates := slices.SortedFunc(maps.Keys(sessions), time.Time.Compare)
	if !slices.Equal(labels, dates) {
		t.Errorf("days labelled %v, want the trading dates with minutes %v", labels, dates)
	}

	// Hours are derived from minutes and count from 9:30 (#60).
	week := now.AddDate(0, 0, -7).UnixMilli()
	hours, err := marketdata.Derive(c, clock.System{}).History(t.Context(), marketdata.HistoryRequest{Symbol: "AAPL", TF: marketdata.TF1h, From: week, To: now.UnixMilli()})
	if err != nil || len(hours) == 0 {
		t.Fatalf("History 1h = %d bars, %v", len(hours), err)
	}
	for _, h := range hours {
		if bt := time.UnixMilli(h.T).In(cal.Zone); bt.Minute() != 30 || !cal.Open(bt) {
			t.Errorf("an hour opens at %v, not at half past in the session", bt)
		}
	}
	t.Logf("%d minutes, %d days and %d hours from %s", len(minutes), len(days), len(hours), time.UnixMilli(from).UTC().Format(time.DateOnly))

	// AAPL split 4-for-1 on 2020-08-31 and pays a dividend every quarter.
	actions, err := c.CorporateActions(t.Context(), "AAPL")
	if err != nil {
		t.Fatalf("CorporateActions: %v", err)
	}
	split := marketdata.CorporateAction{ExDate: "2020-08-31", Kind: marketdata.Split, Value: 4}
	dividends := 0
	for _, a := range actions {
		if a.Kind == marketdata.Dividend && a.ExDate >= "2024-01-01" && a.ExDate < "2025-01-01" {
			dividends++
		}
	}
	if !slices.Contains(actions, split) || dividends != 4 {
		t.Errorf("AAPL's %d actions lack the 2020 4-for-1 split, or have %d dividends in 2024, want 4", len(actions), dividends)
	}
	t.Logf("%d corporate actions of AAPL", len(actions))

	// Outside the session Alpaca sends nothing after the subscription, so
	// running until the deadline is its acceptance of the key and the
	// subscription; in the session a minute bar arrives too.
	wait := 10 * time.Second
	open := cal.Open(now) && cal.Open(now.Add(2*time.Minute))
	if open {
		wait = 75 * time.Second
	}
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	updates := make(sink, 1000)
	if err := c.Stream(ctx, []marketdata.StreamSub{aaplDay, {Symbol: "AAPL", TF: marketdata.TF1m}}, nil, updates); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Stream = %v, want it running until the deadline", err)
	}
	if open && len(updates) == 0 {
		t.Errorf("no bar streamed in %v of the session", wait)
	}
	t.Logf("streamed %d updates in %v, session open %v", len(updates), wait, open)
}

func TestTheKeyAndSecretStayOutOfErrorsLogsAndStatus(t *testing.T) {
	key, secret := "PKTESTKEY0000000", "test-secret-0000"
	echo := `{"message":"rejected ` + key + ` ` + secret + `"}`
	src := &source{}
	sv := &streamServer{authReply: `[{"T":"error","code":402,"msg":"auth failed for ` + key + ` ` + secret + `"}]`}
	c := newConnector(src, clock.NewFake(time.UnixMilli(0)), alpaca.Options{StreamURL: sv.start(t)})
	errs := make([]error, 0, 4)
	for _, status := range []int{http.StatusForbidden, http.StatusBadRequest, http.StatusBadGateway} {
		src.queue(status, nil, echo)
		_, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "AAPL", TF: marketdata.TF1m, From: 0, To: minute})
		errs = append(errs, err)
	}

	// The stream fails under the core, which logs the error and keeps it for
	// the source's status.
	var logs bytes.Buffer
	s := marketdata.NewStreams(c, make(sink, 10), bus.New[marketdata.StreamState](), clock.System{},
		slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	s.Acquire(marketdata.Instrument{Symbol: "AAPL", Session: session.USEquities, Status: marketdata.StatusActive}, marketdata.TF1D)
	var status error
	for deadline := time.Now().Add(10 * time.Second); status == nil && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
		_, status = s.Failing()
	}
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	errs = append(errs, status)

	for _, err := range errs {
		if err == nil || strings.Contains(err.Error(), key) || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "[redacted]") {
			t.Errorf("error %v, want Alpaca's message with the key and secret redacted", err)
		}
	}
	if out := logs.String(); !strings.Contains(out, "[redacted]") || strings.Contains(out, key) || strings.Contains(out, secret) {
		t.Errorf("logs %s, want the stream's failure without the key or secret", out)
	}
}
