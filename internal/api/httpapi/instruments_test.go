// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

func getJSON(t *testing.T, h http.Handler, path string, status int, v any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	if rec.Code != status {
		t.Fatalf("GET %s = %d %s, want %d", path, rec.Code, rec.Body, status)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatal(err)
	}
}

func TestInstrumentSearchPagesByKey(t *testing.T) {
	store := newStore(t)
	more := []marketdata.Instrument{
		{Source: "test", Symbol: "XA", Display: "XA/USD", Kind: marketdata.KindCryptoPerp, Base: "XA", Quote: "USD", TickSize: 1, LotSize: 1, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusHalted},
		{Source: "test", Symbol: "XB", Display: "XB/USD", Kind: marketdata.KindCryptoSpot, Base: "XB", Quote: "USD", TickSize: 1, LotSize: 1, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusDelisted},
	}
	if err := store.UpsertInstruments(t.Context(), more); err != nil {
		t.Fatal(err)
	}
	h := handler(store, store, nil)

	var keys []string
	path := "/api/v1/instruments?query=x&pageSize=2"
	for range 3 {
		var page instrumentPage
		getJSON(t, h, path, http.StatusOK, &page)
		for _, in := range page.Items {
			keys = append(keys, in.Key)
		}
		if page.NextPageToken == "" {
			break
		}
		path = "/api/v1/instruments?query=x&pageSize=2&pageToken=" + page.NextPageToken
	}
	if diff := cmp.Diff([]string{"test:X", "test:XA", "test:XB"}, keys); diff != "" {
		t.Errorf("keys over the pages (-want +got):\n%s", diff)
	}

	var ranked instrumentPage
	getJSON(t, h, "/api/v1/instruments?query=x", http.StatusOK, &ranked)
	if len(ranked.Items) < 3 || ranked.Items[0].Key != "test:X" || ranked.Items[2].Status != "delisted" {
		t.Errorf("query=x = %+v, want test:X first and the delisted test:XB last", ranked.Items)
	}

	var perps instrumentPage
	getJSON(t, h, "/api/v1/instruments?kind=crypto_perp", http.StatusOK, &perps)
	if len(perps.Items) != 1 || perps.Items[0].Key != "test:XA" || perps.NextPageToken != "" {
		t.Errorf("kind=crypto_perp = %+v, want only test:XA", perps)
	}
	var empty instrumentPage
	getJSON(t, h, "/api/v1/instruments?query=zzz", http.StatusOK, &empty)
	if empty.Items == nil || len(empty.Items) != 0 {
		t.Errorf("a search without matches = %+v, want an empty list", empty)
	}
}

func TestGetInstrumentByKey(t *testing.T) {
	h := serve(t)
	var got instrument
	getJSON(t, h, "/api/v1/instruments/test:X", http.StatusOK, &got)
	want := instrument{
		Key: "test:X", Source: "test", Symbol: "X", Display: "X/USD", Kind: "crypto_spot", Base: "X", Quote: "USD",
		TickSize: 0.01, LotSize: 0.1, Session: "24x7", Timezone: "UTC", Status: "active",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("instrument (-want +got):\n%s", diff)
	}
}

func TestInstrumentErrorsAreProblemDetails(t *testing.T) {
	h := serve(t)
	for _, tt := range []struct {
		path   string
		status int
		typ    string
	}{
		{"/api/v1/instruments/test:NOPE", 404, "urn:wickframe:problem:not-found"},
		{"/api/v1/instruments/nokey", 404, "urn:wickframe:problem:not-found"},
		{"/api/v1/instruments?pageToken=not*base64", 400, "urn:wickframe:problem:bad-request"},
		{"/api/v1/instruments?pageToken=dGVzdDpY", 400, "urn:wickframe:problem:bad-request"}, // "test:X", no rank
		{"/api/v1/instruments?pageSize=501", 422, "urn:wickframe:problem:validation-error"},
		{"/api/v1/instruments?kind=bond", 422, "urn:wickframe:problem:validation-error"},
	} {
		var p Problem
		getJSON(t, h, tt.path, tt.status, &p)
		if p.Type != tt.typ {
			t.Errorf("GET %s type = %s, want %s", tt.path, p.Type, tt.typ)
		}
	}
}
