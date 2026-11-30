// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"log/slog"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
)

func TestSourcesListsTheEnabledSourcesWithTheirTerms(t *testing.T) {
	mux := http.NewServeMux()
	New(mux, Services{Log: slog.New(slog.DiscardHandler), Sources: map[string]marketdata.ConnectorInfo{
		"binance": {ID: "binance", Name: "Binance", TermsURL: "https://www.binance.com/en/terms", Freshness: marketdata.FreshnessRealtime},
		"fake":    {ID: "fake", Name: "Fake market", TermsURL: "https://example.org/terms", Freshness: marketdata.FreshnessRealtime},
	}})
	var got sourceList
	getJSON(t, mux, "/api/v1/sources", http.StatusOK, &got)
	want := sourceList{Items: []source{
		{Slug: "binance", Connector: "binance", Name: "Binance", TermsURL: "https://www.binance.com/en/terms", Freshness: "realtime"},
		{Slug: "fake", Connector: "fake", Name: "Fake market", TermsURL: "https://example.org/terms", Freshness: "realtime"},
	}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("sources (-want +got):\n%s", diff)
	}
}
