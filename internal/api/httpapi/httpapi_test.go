// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAnUnknownAPIPathIsAProblemAndOtherPathsReachTheWebApp(t *testing.T) {
	mux := http.NewServeMux()
	New(mux, Services{Log: slog.New(slog.DiscardHandler)})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "app") })

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/nope", nil))
	var p Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("body %q: %v", rec.Body, err)
	}
	if rec.Code != http.StatusNotFound || rec.Header().Get("Content-Type") != "application/problem+json" ||
		p.Status != http.StatusNotFound || p.Type != "urn:wickframe:problem:not-found" {
		t.Errorf("GET /api/v1/nope = %d %q %+v, want a 404 problem", rec.Code, rec.Header().Get("Content-Type"), p)
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/chart/x", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "app" {
		t.Errorf("GET /chart/x = %d %q, want the app", rec.Code, rec.Body)
	}
}
