// SPDX-License-Identifier: AGPL-3.0-only

package oanda_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/marketdata/connector/oanda"
	"github.com/amanuelmr/wickframe/internal/marketdata/session"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/pkg/connectortest"
)

const (
	t0     = int64(1_767_225_600_000) // 2026-01-01T00:00:00Z
	minute = int64(60_000)
	day    = 24 * 60 * minute
)

var fixtures = filepath.Join("..", "..", "..", "..", "testdata", "connectors", "oanda")

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtures, name)) //nolint:gosec // fixture names are constants
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func streamLines(t *testing.T) []string {
	t.Helper()
	return strings.Split(strings.TrimSpace(string(fixture(t, "pricing_stream.jsonl"))), "\n")
}

// source simulates OANDA's REST and stream hosts: the accounts and
// instruments fixtures; candles of a synthetic M1 series from t0, from a
// time on, includeFirst honoured and count capped at 5000; and pricing
// streams, the nth of which sends streams[n] and then stays open, or ends if
// drop is set. Queued responses are served first.
type source struct {
	bars    int
	streams [][]string
	drop    bool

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
	path := req.URL.Path
	switch {
	case path == "/v3/accounts":
		return s.file("accounts.json")
	case strings.HasSuffix(path, "/instruments"):
		return s.file("instruments.json")
	case strings.HasSuffix(path, "/pricing/stream"):
		n := 0
		for _, r := range s.requests {
			if strings.HasSuffix(r.URL.Path, "/pricing/stream") {
				n++
			}
		}
		var script []string
		if n <= len(s.streams) {
			script = s.streams[n-1]
		}
		pr, pw := io.Pipe()
		go func() {
			for _, l := range script {
				if _, err := io.WriteString(pw, l+"\n"); err != nil {
					return
				}
			}
			if !s.drop {
				<-req.Context().Done()
			}
			_ = pw.Close()
		}()
		return &http.Response{StatusCode: http.StatusOK, Body: pr}, nil
	}
	q := req.URL.Query()
	from, _ := strconv.ParseFloat(q.Get("from"), 64)
	count, _ := strconv.Atoi(q.Get("count"))
	count = min(count, 5000)
	var rows []string
	for i := range s.bars {
		t := t0 + int64(i)*minute
		if (t > int64(from*1000) || t == int64(from*1000) && q.Get("includeFirst") != "false") && len(rows) < count {
			rows = append(rows, row(i))
		}
	}
	return response(http.StatusOK, `{"instrument":"EUR_USD","granularity":"M1","candles":[`+strings.Join(rows, ",")+`]}`), nil
}

func (s *source) file(name string) (*http.Response, error) {
	b, err := os.ReadFile(filepath.Join(fixtures, name)) //nolint:gosec // fixture names are constants
	if err != nil {
		return nil, fmt.Errorf("round trip: %w", err)
	}
	return response(http.StatusOK, string(b)), nil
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

// row is bar i in the format of candles_m1.json, with made-up prices.
func row(i int) string {
	o := 1.1 + float64(i%20)/1000
	return fmt.Sprintf(`{"complete":true,"volume":10,"time":"%d.000000000","mid":{"o":"%.4f","h":"%.4f","l":"%.4f","c":"%.4f"}}`, (t0+int64(i)*minute)/1000, o, o+0.001, o-0.001, o+0.0005)
}

func newConnector(src *source) *oanda.Connector {
	return oanda.New(oanda.Options{
		Token: "test-token", HTTPClient: &http.Client{Transport: src}, Clock: clock.NewFake(time.UnixMilli(t0)),
		RESTURL: "https://rest.test", StreamURL: "https://stream.test",
	})
}

var eur1m = marketdata.StreamSub{Symbol: "EUR_USD", TF: marketdata.TF1m}

func TestConformance(t *testing.T) {
	connectortest.Run(t, connectortest.Fixture{
		New: func(t *testing.T) marketdata.Connector {
			return newConnector(&source{bars: 12_000, streams: [][]string{streamLines(t)}})
		},
		// 11,000 bars take three requests of at most 5000.
		History: marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF1m, From: t0, To: t0 + 11_000*minute},
		Empty:   marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF1m, From: t0 - 100*minute, To: t0},
		Stream:  eur1m,
		Dropped: func(t *testing.T) marketdata.Connector {
			return newConnector(&source{streams: [][]string{streamLines(t)[:4]}, drop: true})
		},
	})
}

func TestRequestsCarryTheTokenAndAskForUnixTimes(t *testing.T) {
	src := &source{bars: 10}
	if _, err := newConnector(src).History(t.Context(), marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF1m, From: t0, To: t0 + 10*minute}); err != nil {
		t.Fatal(err)
	}
	r := src.requests[0]
	if r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("Accept-Datetime-Format") != "UNIX" {
		t.Errorf("headers %v, want the bearer token and UNIX times", r.Header)
	}
	if r.URL.Path != "/v3/instruments/EUR_USD/candles" || r.URL.Query().Get("price") != "M" || r.URL.Query().Get("from") != "1767225600.000" {
		t.Errorf("asked %s, want midpoint candles from the range's start", r.URL)
	}
}

func TestHistoryLeavesOutTheFormingCandle(t *testing.T) {
	src := &source{}
	src.queue(http.StatusOK, string(fixture(t, "candles_m1.json")))
	got, err := newConnector(src).History(t.Context(), marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF1m, From: t0, To: t0 + 3*minute})
	if err != nil {
		t.Fatal(err)
	}
	want := []marketdata.Candle{
		{TF: marketdata.TF1m, T: t0, O: 1.1, H: 1.1005, L: 1.0995, C: 1.1002, V: 42},
		{TF: marketdata.TF1m, T: t0 + minute, O: 1.1002, H: 1.101, L: 1.1001, C: 1.1008, V: 37},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("candles (-want +got):\n%s", diff)
	}
}

func TestHistoryLabelsDaysByTheirTradingDate(t *testing.T) {
	src := &source{}
	src.queue(http.StatusOK, string(fixture(t, "candles_d.json")))
	mon := int64(1_767_571_200_000) // 2026-01-05T00:00:00Z
	got, err := newConnector(src).History(t.Context(), marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF1D, From: mon, To: mon + 3*day})
	if err != nil {
		t.Fatal(err)
	}
	// Monday's candle opens on Sunday at 17:00 New York; Wednesday's is forming.
	if len(got) != 2 || got[0].T != mon || got[1].T != mon+day || got[0].V != 91234 {
		t.Errorf("days %+v, want Monday and Tuesday labelled at 00:00 UTC", got)
	}
	if q := src.requests[0].URL.Query(); q.Get("granularity") != "D" || q.Get("from") != strconv.FormatInt((mon-day)/1000, 10)+".000" {
		t.Errorf("asked %v, want days from a day before the range", q)
	}

	// In summer 17:00 New York is 21:00 UTC.
	src.queue(http.StatusOK, `{"candles":[{"complete":true,"volume":1,"time":"1783285200.000000000","mid":{"o":"1","h":"1","l":"1","c":"1"}}]}`)
	jul := int64(1_783_296_000_000) // Monday 2026-07-06T00:00:00Z
	if got, err := newConnector(src).History(t.Context(), marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF1D, From: jul, To: jul + day}); err != nil || len(got) != 1 || got[0].T != jul {
		t.Errorf("summer day %+v, %v; want it labelled Monday 2026-07-06", got, err)
	}
}

func TestHistoryPagesForwardWithoutRepeatingTheLastCandle(t *testing.T) {
	src := &source{bars: 12_000}
	got, err := newConnector(src).History(t.Context(), marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF1m, From: t0, To: t0 + 11_000*minute})
	if err != nil || len(got) != 11_000 || got[10_999].T != t0+10_999*minute {
		t.Fatalf("History = %d bars, %v; want 11,000", len(got), err)
	}
	for i, b := range got {
		if b.T != t0+int64(i)*minute {
			t.Fatalf("bar %d opens at %d, want %d", i, b.T, t0+int64(i)*minute)
		}
	}
	second := src.requests[1].URL.Query()
	if second.Get("from") != strconv.FormatInt((t0+4999*minute)/1000, 10)+".000" || second.Get("includeFirst") != "false" {
		t.Errorf("second request %v, want from the last candle, leaving it out", second)
	}
}

func TestA429PausesTheHostThenRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &source{bars: 10}
		src.queue(http.StatusTooManyRequests, string(fixture(t, "error_429.json")))
		c := oanda.New(oanda.Options{Token: "test-token", HTTPClient: &http.Client{Transport: src}})
		start := time.Now()
		got, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF1m, From: t0, To: t0 + 10*minute})
		if err != nil || len(got) != 10 || len(src.requests) != 2 {
			t.Fatalf("History = %d bars, %v after %d requests; want 10 after a retry", len(got), err, len(src.requests))
		}
		if waited := time.Since(start); waited > time.Second {
			t.Errorf("waited %v, want at most the 1 s backoff ceiling", waited)
		}
	})
}

func TestABadTokenOrInstrumentIsRefused(t *testing.T) {
	for status, name := range map[int]string{http.StatusUnauthorized: "error_401.json", http.StatusBadRequest: "error_400.json"} {
		src := &source{}
		src.queue(status, string(fixture(t, name)))
		_, err := newConnector(src).History(t.Context(), marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF1m, From: t0, To: t0 + minute})
		if !errors.Is(err, marketdata.ErrRefused) || !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d: ", status)) {
			t.Errorf("History after a %d = %v, want refused with OANDA's message", status, err)
		}
	}
	src := &source{}
	src.queue(http.StatusUnauthorized, string(fixture(t, "error_401.json")))
	err := newConnector(src).Stream(t.Context(), []marketdata.StreamSub{eur1m}, nil, sinkFunc(func(marketdata.CandleUpdate) {}))
	if !errors.Is(err, marketdata.ErrRefused) || !strings.Contains(err.Error(), "Insufficient authorization") {
		t.Errorf("Stream with a bad token = %v, want refused", err)
	}
}

func TestInstrumentsAreTheFirstAccountsCurrencyPairs(t *testing.T) {
	src := &source{}
	got, err := newConnector(src).Instruments(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []marketdata.Instrument{
		{Symbol: "EUR_USD", Display: "EUR/USD", Kind: marketdata.KindFX, Base: "EUR", Quote: "USD", TickSize: 0.00001, LotSize: 1, Session: session.FX, Timezone: "America/New_York", Status: marketdata.StatusActive},
		{Symbol: "USD_JPY", Display: "USD/JPY", Kind: marketdata.KindFX, Base: "USD", Quote: "JPY", TickSize: 0.001, LotSize: 1, Session: session.FX, Timezone: "America/New_York", Status: marketdata.StatusActive},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("instruments, the metal and CFD left out (-want +got):\n%s", diff)
	}
	if p := src.requests[1].URL.Path; p != "/v3/accounts/101-004-1000000-001/instruments" {
		t.Errorf("asked %s, want the first account's instruments", p)
	}
	c := newConnector(src)
	src.requests = nil
	for range 2 {
		if _, err := c.Instruments(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(src.requests) != 3 {
		t.Errorf("sent %d requests, want the accounts asked once", len(src.requests))
	}
}

func TestFromSettings(t *testing.T) {
	o, err := oanda.FromSettings(map[string]string{"environment": "live", "account": "001-1"}, map[string]string{"token": "x"})
	if err != nil || !o.Live || o.Account != "001-1" || o.Token != "x" {
		t.Errorf("FromSettings = %+v, %v", o, err)
	}
	if _, err := oanda.FromSettings(map[string]string{"environment": "demo"}, nil); err == nil {
		t.Error("FromSettings(demo) succeeded")
	}
}

type sinkFunc func(marketdata.CandleUpdate)

func (f sinkFunc) Candle(u marketdata.CandleUpdate) { f(u) }

func mid(bid, ask float64) float64 { return (bid + ask) / 2 }

func TestStreamBuildsMinutesFromMidpoints(t *testing.T) {
	src := &source{streams: [][]string{streamLines(t)}}
	got, err := runStream(t, newConnector(src), nil, 4)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Stream after cancel = %v, want context.Canceled", err)
	}
	a, b, c := mid(1.1, 1.1002), mid(1.0998, 1.1), mid(1.1003, 1.1005)
	// The minute before t0 began before the stream, so it is not sent.
	want := []marketdata.CandleUpdate{
		{Sub: eur1m, T: t0, O: a, H: a, L: a, C: a, V: 1},
		{Sub: eur1m, T: t0, O: a, H: a, L: b, C: b, V: 2},
		{Sub: eur1m, T: t0, O: a, H: a, L: b, C: b, V: 2, Closed: true},
		{Sub: eur1m, T: t0 + minute, O: c, H: c, L: c, C: c, V: 1},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("updates (-want +got):\n%s", diff)
	}
	r := src.requests[len(src.requests)-1]
	if r.URL.Host != "stream.test" || r.URL.Path != "/v3/accounts/101-004-1000000-001/pricing/stream" || r.URL.Query().Get("instruments") != "EUR_USD" {
		t.Errorf("streamed %s, want the first account's EUR_USD prices", r.URL)
	}
}

func TestStreamIgnoresAPriceLateForAClosedMinute(t *testing.T) {
	late := `{"type":"PRICE","time":"1767225659.000000000","instrument":"EUR_USD","tradeable":true,"bids":[{"price":"2"}],"asks":[{"price":"2"}]}`
	lines := streamLines(t)[:5]
	lines = append(lines, late)
	got, err := runStream(t, newConnector(&source{streams: [][]string{lines}, drop: true}), nil, 4)
	if len(got) != 3 || err == nil {
		t.Errorf("Stream = %+v, %v; want the minute closed once, the late price left out, then the drop", got, err)
	}
}

func TestStreamReconnectsForANewSetOfInstrumentsAndKeepsTheBars(t *testing.T) {
	jpy := marketdata.StreamSub{Symbol: "USD_JPY", TF: marketdata.TF1m}
	next := `{"type":"PRICE","time":"1767225640.000000000","instrument":"EUR_USD","tradeable":true,"bids":[{"price":"1.1"}],"asks":[{"price":"1.1"}]}`
	src := &source{streams: [][]string{streamLines(t)[:3], {next}}}
	changes := make(chan []marketdata.StreamSub, 1)
	got, err := runStream(t, newConnector(src), func(n int) {
		if n == 1 {
			changes <- []marketdata.StreamSub{eur1m, jpy}
		}
	}, 2, changes)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Stream after cancel = %v, want context.Canceled", err)
	}
	if len(got) != 2 || got[1].T != t0 || got[1].V != 2 || got[1].C != 1.1 {
		t.Errorf("updates %+v, want the minute carried on with the new stream's price", got)
	}
	var streams []string
	for _, r := range src.requests {
		if strings.HasSuffix(r.URL.Path, "/pricing/stream") {
			streams = append(streams, r.URL.Query().Get("instruments"))
		}
	}
	if !slices.Equal(streams, []string{"EUR_USD", "EUR_USD,USD_JPY"}) {
		t.Errorf("streams of %v, want EUR_USD, then both", streams)
	}
}

func TestStreamEndsWhenTheServerGoesQuiet(t *testing.T) {
	src := &source{streams: [][]string{streamLines(t)[:3]}}
	c := oanda.New(oanda.Options{Token: "x", Account: "1", HTTPClient: &http.Client{Transport: src}, SilenceTimeout: 200 * time.Millisecond})
	err := c.Stream(t.Context(), []marketdata.StreamSub{eur1m}, nil, sinkFunc(func(marketdata.CandleUpdate) {}))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Stream = %v, want the silence's error", err)
	}
	if err := c.Stream(t.Context(), []marketdata.StreamSub{{Symbol: "EUR_USD", TF: marketdata.TF5m}}, nil, nil); err == nil {
		t.Error("Stream of 5m succeeded")
	}
}

// runStream runs Stream of EUR_USD until want updates arrive, calling each
// with the count so far, then stops it and returns the updates and Stream's
// error.
func runStream(t *testing.T, c *oanda.Connector, each func(int), want int, changes ...chan []marketdata.StreamSub) ([]marketdata.CandleUpdate, error) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var ch chan []marketdata.StreamSub
	if len(changes) > 0 {
		ch = changes[0]
	}
	updates := make(chan marketdata.CandleUpdate, want)
	done := make(chan error, 1)
	go func() {
		done <- c.Stream(ctx, []marketdata.StreamSub{eur1m}, ch, sinkFunc(func(u marketdata.CandleUpdate) { updates <- u }))
	}()
	var got []marketdata.CandleUpdate
	for len(got) < want {
		select {
		case u := <-updates:
			got = append(got, u)
			if each != nil {
				each(len(got))
			}
		case err := <-done:
			// select may pick done over updates the sink queued before Stream returned.
			for len(updates) > 0 {
				got = append(got, <-updates)
			}
			return got, err
		case <-time.After(10 * time.Second):
			t.Fatalf("got %d updates in 10s, want %d", len(got), want)
		}
	}
	stop()
	return got, <-done
}

func TestLive(t *testing.T) {
	token := os.Getenv("WICKFRAME_TEST_OANDA_TOKEN")
	if token == "" {
		t.Skip("WICKFRAME_TEST_OANDA_TOKEN is not set")
	}
	c := oanda.New(oanda.Options{Token: token, Live: os.Getenv("WICKFRAME_TEST_OANDA_LIVE") != ""})
	list, err := c.Instruments(t.Context())
	if err != nil || !slices.ContainsFunc(list, func(in marketdata.Instrument) bool { return in.Symbol == "EUR_USD" }) {
		t.Fatalf("Instruments = %d, %v; want EUR_USD among them", len(list), err)
	}
	cal, _ := session.Lookup(session.FX)
	now := time.Now()
	from := now.AddDate(0, 0, -14).UTC().Truncate(24 * time.Hour).UnixMilli()

	// Two weeks of minutes are more than a page of 5000.
	minutes, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF1m, From: from, To: now.UnixMilli()})
	if err != nil || len(minutes) <= 5000 {
		t.Fatalf("History 1m = %d bars, %v; want more than a page", len(minutes), err)
	}
	for i, m := range minutes {
		if i > 0 && m.T <= minutes[i-1].T || m.T%minute != 0 || !cal.Open(time.UnixMilli(m.T)) {
			t.Fatalf("minute %d at %v is out of order or outside the FX session", i, time.UnixMilli(m.T).UTC())
		}
	}
	days, err := c.History(t.Context(), marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF1D, From: from, To: now.UnixMilli()})
	if err != nil || len(days) < 8 {
		t.Fatalf("History 1D = %d bars, %v; want the trading days of two weeks", len(days), err)
	}
	for _, d := range days {
		date := time.UnixMilli(d.T).UTC()
		if _, ok := cal.Day(date.Date()); !ok || d.T%day != 0 {
			t.Errorf("a day is labelled %v, not a trading date at 00:00 UTC", date)
		}
	}
	hours, err := marketdata.Derive(c, clock.System{}).History(t.Context(), marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF4h, From: from, To: now.UnixMilli()})
	if err != nil || len(hours) == 0 {
		t.Fatalf("History 4h = %d bars, %v", len(hours), err)
	}
	for _, h := range hours {
		if bt := time.UnixMilli(h.T).In(cal.Zone); bt.Hour()%4 != 1 || bt.Minute() != 0 {
			t.Errorf("a 4h bar opens at %v, not counting from 17:00 New York", bt)
		}
	}
	t.Logf("%d instruments, %d minutes, %d days, %d 4h bars", len(list), len(minutes), len(days), len(hours))

	// Outside the session OANDA sends heartbeats only, so running until the
	// deadline shows the stream accepted the token and stayed alive.
	ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
	defer stop()
	err = c.Stream(ctx, []marketdata.StreamSub{eur1m}, nil, sinkFunc(func(marketdata.CandleUpdate) {}))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Stream = %v, want it alive until the deadline", err)
	}
}

func TestTheTokenStaysOutOfErrorsLogsAndStatus(t *testing.T) {
	const token = "tok-0123456789abcdef"
	echo := `{"errorMessage":"rejected Authorization: Bearer ` + token + `"}`
	src := &source{}
	c := oanda.New(oanda.Options{
		Token: token, Account: "1", HTTPClient: &http.Client{Transport: src},
		RESTURL: "https://rest.test", StreamURL: "https://stream.test",
	})
	req := marketdata.HistoryRequest{Symbol: "EUR_USD", TF: marketdata.TF1m, From: t0, To: t0 + minute}
	errs := make([]error, 0, 4)
	for _, status := range []int{http.StatusUnauthorized, http.StatusBadGateway} {
		src.queue(status, echo)
		_, err := c.History(t.Context(), req)
		errs = append(errs, err)
	}
	src.queue(http.StatusUnauthorized, echo)
	_, err := c.Instruments(t.Context())
	errs = append(errs, err)

	// The stream fails under the core, which logs the error and keeps it for
	// the source's status.
	src.queue(http.StatusUnauthorized, echo)
	var logs bytes.Buffer
	s := marketdata.NewStreams(c, sinkFunc(func(marketdata.CandleUpdate) {}), bus.New[marketdata.StreamState](), clock.System{},
		slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	s.Acquire(marketdata.Instrument{Symbol: "EUR_USD", Session: session.FX, Status: marketdata.StatusActive}, marketdata.TF1m)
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
		if err == nil || strings.Contains(err.Error(), token) || !strings.Contains(err.Error(), "[redacted]") {
			t.Errorf("error %v, want OANDA's message with the token redacted", err)
		}
	}
	if out := logs.String(); !strings.Contains(out, "[redacted]") || strings.Contains(out, token) {
		t.Errorf("logs %s, want the stream's failure without the token", out)
	}
}
