// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/indicator/cache"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/script"
	"github.com/amanuelmr/wickframe/internal/store/sqlite"
	"github.com/amanuelmr/wickframe/internal/store/storetest"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// newStore returns a store whose catalogue holds test:X, with storetest bars 0
// to 9, and src:Y, which has no bars.
func newStore(t *testing.T) *sqlite.Store {
	t.Helper()
	store, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "wickframe.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	listed := []marketdata.Instrument{
		{Source: "test", Symbol: "X", Display: "X/USD", Kind: marketdata.KindCryptoSpot, Base: "X", Quote: "USD", TickSize: 0.01, LotSize: 0.1, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusActive},
		{Source: "src", Symbol: "Y", Display: "Y/USD", Kind: marketdata.KindCryptoSpot, Base: "Y", Quote: "USD", TickSize: 0.01, LotSize: 0.1, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusActive},
	}
	if err := store.UpsertInstruments(t.Context(), listed); err != nil {
		t.Fatal(err)
	}
	x, err := store.Instrument(t.Context(), "test", "X")
	if err != nil {
		t.Fatal(err)
	}
	bars := make([]marketdata.Candle, 10)
	for i := range bars {
		bars[i] = storetest.Bar(int64(i))
		bars[i].InstrumentID = x.ID
	}
	if err := store.UpsertCandles(t.Context(), bars); err != nil {
		t.Fatal(err)
	}
	return store
}

// serve returns a handler for the API over newStore, with no sources.
func serve(t *testing.T) http.Handler {
	t.Helper()
	store := newStore(t)
	return handler(store, store, nil)
}

func handler(candles marketdata.CandleRepository, store *sqlite.Store, connectors marketdata.ConnectorMap) http.Handler {
	mux := http.NewServeMux()
	history := marketdata.NewHistory(candles, store, clock.System{}, connectors)
	log := slog.New(slog.DiscardHandler)
	New(mux, Services{
		Instruments: store,
		History:     history,
		Indicators:  cache.New(cache.Registry(indicator.Builtins), candles, history, bus.New[marketdata.CandleUpdate](), bus.New[marketdata.Gap](), bus.New[cache.Event](), log),
		Sources:     marketdata.NewSourceService(store, nil, nil, marketdata.NewRegistry(context.Background(), nil, store, nil, nil, clock.System{}, log), clock.System{}, log),
		Workspace:   workspace.NewService(store, clock.System{}),
		Alerts:      alert.NewService(store, clock.System{}, func(id.ID) {}),
		Scripts:     script.NewService(store, nil, clock.System{}, log),
		Log:         log,
	})
	return mux
}

type page struct {
	Bars []struct {
		T int64 `json:"t"`
	} `json:"bars"`
	NextTo          *int64 `json:"nextTo"`
	HistoryComplete bool   `json:"historyComplete"`
	Gaps            []struct {
		From int64 `json:"from"`
		To   int64 `json:"to"`
	} `json:"gaps"`
}

func get(t *testing.T, h http.Handler, query string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/candles?"+query, nil))
	return rec
}

func getPage(t *testing.T, h http.Handler, query string) page {
	t.Helper()
	rec := get(t, h, query)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET ?%s = %d %s", query, rec.Code, rec.Body)
	}
	var p page
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// summary describes a page by bar numbers: "6-9 next=6" or "0-1 complete".
func summary(p page) string {
	n := func(t int64) int64 { return (t - storetest.T0) / 3_600_000 }
	s := "empty"
	if len(p.Bars) > 0 {
		s = fmt.Sprintf("%d-%d", n(p.Bars[0].T), n(p.Bars[len(p.Bars)-1].T))
	}
	if p.NextTo != nil {
		s += fmt.Sprintf(" next=%d", n(*p.NextTo+1))
	}
	if p.HistoryComplete {
		s += " complete"
	}
	return s
}

func TestCandlesPageBackwardsFromTheNewestBar(t *testing.T) {
	h := serve(t)
	var got []string
	query := "instrument=test:X&tf=1h&limit=4"
	for range 4 {
		p := getPage(t, h, query)
		got = append(got, summary(p))
		if p.NextTo == nil {
			break
		}
		query = fmt.Sprintf("instrument=test:X&tf=1h&limit=4&to=%d", *p.NextTo)
	}
	if diff := cmp.Diff([]string{"6-9 next=6", "2-5 next=2", "0-1 complete"}, got); diff != "" {
		t.Errorf("pages (-want +got):\n%s", diff)
	}
}

func TestCandlesListTheUnrecoverableGapsFromTheFirstBarOn(t *testing.T) {
	store := newStore(t)
	h := handler(store, store, nil)
	y, err := store.Instrument(t.Context(), "src", "Y")
	if err != nil {
		t.Fatal(err)
	}
	// Hours 1 and 7 are missing, as a gap holding a bar is dropped.
	hours := []int64{0, 2, 3, 4, 5, 6, 8, 9}
	bars := make([]marketdata.Candle, len(hours))
	for i, h := range hours {
		bars[i] = storetest.Bar(h)
		bars[i].InstrumentID = y.ID
	}
	if err := store.UpsertCandles(t.Context(), bars); err != nil {
		t.Fatal(err)
	}
	hour := int64(3_600_000)
	for i, r := range []marketdata.Range{{From: 1, To: 2}, {From: 7, To: 8}} {
		g := marketdata.Gap{
			ID: id.New(time.UnixMilli(storetest.T0 + int64(i))), Series: marketdata.Series{InstrumentID: y.ID, TF: marketdata.TF1h},
			Range:  marketdata.Range{From: storetest.T0 + r.From*hour, To: storetest.T0 + r.To*hour},
			Reason: marketdata.GapSourceMissing, Status: marketdata.GapUnrecoverable, UpdatedAt: storetest.T0,
		}
		if err := store.AddGap(t.Context(), g); err != nil {
			t.Fatal(err)
		}
	}
	tos := []int64{9, 5, 1}
	got := make([]string, 0, len(tos))
	for _, to := range tos {
		p := getPage(t, h, fmt.Sprintf("instrument=src:Y&tf=1h&limit=4&to=%d", storetest.T0+to*hour))
		var s []string
		for _, g := range p.Gaps {
			s = append(s, fmt.Sprintf("%d-%d", (g.From-storetest.T0)/hour, (g.To-storetest.T0)/hour))
		}
		got = append(got, summary(p)+" gaps "+strings.Join(s, ","))
	}
	if diff := cmp.Diff([]string{"5-9 next=5 gaps 7-8", "2-5 next=2 gaps ", "0-0 complete gaps 1-2"}, got); diff != "" {
		t.Errorf("pages (-want +got):\n%s", diff)
	}
}

func TestCandlesRangeIncludesFromAndTo(t *testing.T) {
	h := serve(t)
	for _, tt := range []struct{ query, want string }{
		{fmt.Sprintf("instrument=test:X&tf=1h&to=%d", storetest.Bar(5).T), "0-5 complete"},
		{fmt.Sprintf("instrument=test:X&tf=1h&from=%d&to=%d", storetest.Bar(3).T, storetest.Bar(5).T), "3-5"},
		{fmt.Sprintf("instrument=test:X&tf=1h&from=%d&to=%d&limit=2", storetest.Bar(3).T, storetest.Bar(5).T), "4-5 next=4"},
		{fmt.Sprintf("instrument=test:X&tf=1h&to=%d", storetest.T0-1), "empty complete"},
		{"instrument=test:X&tf=1h&to=9223372036854775807", "0-9 complete"},
		{"instrument=test:X&tf=1D", "empty complete"},
	} {
		if got := summary(getPage(t, h, tt.query)); got != tt.want {
			t.Errorf("?%s = %s, want %s", tt.query, got, tt.want)
		}
	}
}

type failingRepo struct{ marketdata.CandleRepository }

func (failingRepo) Candles(context.Context, marketdata.CandleRange) ([]marketdata.Candle, error) {
	return nil, errors.New("disk I/O error at /secret/path")
}

// failingSource is a connector whose History always fails.
type failingSource struct{ marketdata.Connector }

func (failingSource) Info() marketdata.ConnectorInfo { return marketdata.ConnectorInfo{} }

func (failingSource) History(context.Context, marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	return nil, errors.New("dial tcp: connection refused")
}

// rareSource is a connector with an hourly bar every 50 hours from first,
// closed by now, and the daily bars they make.
type rareSource struct {
	marketdata.Connector
	first, now int64
}

func (rareSource) Info() marketdata.ConnectorInfo { return marketdata.ConnectorInfo{} }

func (s rareSource) History(_ context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	length := time.Hour.Milliseconds()
	if req.TF == marketdata.TF1D {
		length *= 24
	}
	var out []marketdata.Candle
	for t := s.first; t < req.To; t += 50 * time.Hour.Milliseconds() {
		open := t - t%length
		if open >= req.From && open < req.To && open+length <= s.now && (len(out) == 0 || out[len(out)-1].T != open) {
			out = append(out, marketdata.Candle{TF: req.TF, T: open, O: 1, H: 1, L: 1, C: 1, V: 1})
		}
	}
	return out, nil
}

func TestCandlesPageOnThroughShortPagesToTheFirstBar(t *testing.T) {
	store := newStore(t)
	now, hour := time.Now().UnixMilli(), time.Hour.Milliseconds()
	src := rareSource{first: now - now%hour - 1000*hour, now: now}
	h := handler(store, store, marketdata.ConnectorMap{"src": src})
	var got []int64
	short := 0
	query := "instrument=src:Y&tf=1h&limit=4"
	for range 100 {
		p := getPage(t, h, query)
		for i := range p.Bars {
			got = slices.Insert(got, i, p.Bars[i].T)
		}
		if p.NextTo == nil {
			if !p.HistoryComplete {
				t.Error("the last page is not complete")
			}
			break
		}
		if len(p.Bars) < 4 {
			short++
		}
		query = fmt.Sprintf("instrument=src:Y&tf=1h&limit=4&to=%d", *p.NextTo)
	}
	var want []int64
	for t := src.first; t+hour <= now; t += 50 * hour {
		want = append(want, t)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("bars (-want +got):\n%s", diff)
	}
	if short == 0 {
		t.Error("no page was short, so none tested going on past one")
	}
}

func TestCandlesErrorsAreProblemDetails(t *testing.T) {
	store := newStore(t)
	h := handler(store, store, nil)
	for _, tt := range []struct {
		h          http.Handler
		query      string
		status     int
		typ        string
		withDetail bool
	}{
		{h, "instrument=test:Y&tf=1h", 404, "urn:wickframe:problem:not-found", true},
		{h, "instrument=test:X&tf=1h&limit=5001", 422, "urn:wickframe:problem:validation-error", true},
		{h, "instrument=test:X&tf=1h&limit=0", 422, "urn:wickframe:problem:validation-error", true},
		{h, "instrument=test:X&tf=7m", 422, "urn:wickframe:problem:validation-error", true},
		{h, "instrument=test:X", 422, "urn:wickframe:problem:validation-error", true},
		{h, "instrument=test:X&tf=1h&to=soon", 422, "urn:wickframe:problem:validation-error", true},
		{handler(failingRepo{}, store, nil), "instrument=test:X&tf=1h", 500, "urn:wickframe:problem:internal-error", false},
		{handler(store, store, marketdata.ConnectorMap{"src": failingSource{}}), "instrument=src:Y&tf=1h", 502, "urn:wickframe:problem:source-error", true},
	} {
		rec := get(t, tt.h, tt.query)
		var p Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatalf("?%s: %v in %s", tt.query, err, rec.Body)
		}
		if rec.Code != tt.status || p.Status != tt.status || p.Type != tt.typ || (p.Detail != "") != tt.withDetail {
			t.Errorf("?%s = %d %s, want %d with type %s", tt.query, rec.Code, rec.Body, tt.status, tt.typ)
		}
		if body := rec.Body.String(); strings.Contains(body, "/secret/path") || strings.Contains(body, "refused") {
			t.Errorf("?%s leaks the cause: %s", tt.query, body)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
			t.Errorf("?%s Content-Type = %q", tt.query, ct)
		}
	}
}
