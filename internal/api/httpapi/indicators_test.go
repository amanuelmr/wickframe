// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/indicator"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/store/storetest"
)

func TestTheCatalogueListsParamsInOrderWithTheirSchema(t *testing.T) {
	rec := httptest.NewRecorder()
	serve(t).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/indicators", nil))
	var got struct {
		Indicators []struct {
			ID     string `json:"id"`
			Params []struct {
				ID     string         `json:"id"`
				Schema map[string]any `json:"schema"`
			} `json:"params"`
			Levels []float64   `json:"levels"`
			Range  *[2]float64 `json:"range"`
		} `json:"indicators"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Indicators) != len(indicator.Builtins.Descriptors()) {
		t.Fatalf("got %d indicators: %s", len(got.Indicators), rec.Body)
	}
	rsi := got.Indicators[2]
	if rsi.ID != "rsi" || len(rsi.Params) != 2 || rsi.Params[0].ID != "length" || rsi.Params[1].ID != "source" {
		t.Fatalf("rsi = %+v", rsi)
	}
	want := map[string]any{"title": "Length", "type": "integer", "default": 14.0, "minimum": 2.0, "maximum": 500.0}
	if diff := cmp.Diff(want, rsi.Params[0].Schema); diff != "" {
		t.Errorf("length schema (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]float64{30, 70}, rsi.Levels); diff != "" || rsi.Range == nil || *rsi.Range != [2]float64{0, 100} {
		t.Errorf("rsi levels %v, range %v", rsi.Levels, rsi.Range)
	}
}

type seriesPage struct {
	Points []struct {
		T      int64               `json:"t"`
		Values map[string]*float64 `json:"values"`
	} `json:"points"`
	NextTo          *int64 `json:"nextTo"`
	HistoryComplete bool   `json:"historyComplete"`
}

// rising returns a handler over newStore with the closes of bars 0 to 9
// corrected to 1 to 10, so SMA(3) at bar i is i.
func rising(t *testing.T) http.Handler {
	t.Helper()
	store := newStore(t)
	bars := make([]marketdata.Candle, 10)
	x, _ := store.Instrument(t.Context(), "test", "X")
	for i := range bars {
		bars[i] = storetest.Bar(int64(i))
		bars[i].InstrumentID, bars[i].C, bars[i].L, bars[i].Rev = x.ID, float64(i+1), 0, 1
	}
	if err := store.UpsertCandles(t.Context(), bars); err != nil {
		t.Fatal(err)
	}
	return handler(store, store, nil)
}

func getSeries(t *testing.T, h http.Handler, id, query string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/indicators/"+id+"/series?"+query, nil))
	return rec
}

// values describes a page of SMA values by bar number: "3:3 4:4 next=3".
func values(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	var p seriesPage
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	s := ""
	for _, pt := range p.Points {
		v := "null"
		if pt.Values["sma"] != nil {
			v = fmt.Sprint(*pt.Values["sma"])
		}
		s += fmt.Sprintf("%d:%s ", (pt.T-storetest.T0)/3_600_000, v)
	}
	if p.NextTo != nil {
		s += fmt.Sprintf("next=%d", (*p.NextTo+1-storetest.T0)/3_600_000)
	}
	if p.HistoryComplete {
		s += "complete"
	}
	return s
}

func TestTheSeriesIsAlignedToBarsWithNullDuringWarmUp(t *testing.T) {
	h := rising(t)
	params := "params=" + url.QueryEscape(`{"length":3}`)
	for _, tt := range []struct{ query, want string }{
		{"instrument=test:X&tf=1h&" + params, "0:null 1:null 2:2 3:3 4:4 5:5 6:6 7:7 8:8 9:9 complete"},
		// The warm-up bars before from are read too.
		{fmt.Sprintf("instrument=test:X&tf=1h&from=%d&to=%d&%s", storetest.Bar(5).T, storetest.Bar(6).T, params), "5:5 6:6 "},
		{"instrument=test:X&tf=1h&limit=3&" + params, "7:7 8:8 9:9 next=7"},
		// The default length, 9, needs 8 bars of warm-up.
		{"instrument=test:X&tf=1h&limit=3", "7:null 8:5 9:6 next=7"},
	} {
		if got := values(t, getSeries(t, h, "sma", tt.query)); got != tt.want {
			t.Errorf("?%s = %s, want %s", tt.query, got, tt.want)
		}
	}
}

func TestInvalidSeriesParamsAreNamedInA422(t *testing.T) {
	h := serve(t)
	for _, tt := range []struct{ id, query, location string }{
		{"sma", "instrument=test:X&tf=1h&params=" + url.QueryEscape(`{"length":0}`), "query.params.length"},
		{"sma", "instrument=test:X&tf=1h&params=" + url.QueryEscape(`{"len":3}`), "query.params.len"},
		{"rsi", "instrument=test:X&tf=1h&params=" + url.QueryEscape(`{"source":"volume"}`), "query.params.source"},
		{"sma", "instrument=test:X&tf=1h&params=length%3D3", "query.params"},
	} {
		rec := getSeries(t, h, tt.id, tt.query)
		var p Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 422 || p.Type != "urn:wickframe:problem:validation-error" || len(p.Errors) != 1 || p.Errors[0].Location != tt.location {
			t.Errorf("?%s = %d %s, want a 422 at %s", tt.query, rec.Code, rec.Body, tt.location)
		}
	}
	for _, query := range []string{"nope/series?instrument=test:X&tf=1h", "sma/series?instrument=test:Z&tf=1h"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/indicators/"+query, nil))
		if rec.Code != 404 {
			t.Errorf("%s = %d %s, want 404", query, rec.Code, rec.Body)
		}
	}
}
