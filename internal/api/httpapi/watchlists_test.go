// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

const cryptoID = "019b3a00-0000-7000-8000-0000000000b1"

type watchlistBody struct {
	Type     string `json:"type"`
	Name     string `json:"name"`
	Items    int    `json:"items"`
	Version  int    `json:"version"`
	Sections []struct {
		Name  string   `json:"name"`
		Items []string `json:"items"`
	} `json:"sections"`
	Watchlist *watchlistBody `json:"watchlist"`
	Errors    []struct {
		Location string `json:"location"`
	} `json:"errors"`
}

// rows shows a watchlist's sections as "name: a b".
func rows(b watchlistBody) []string {
	out := make([]string, len(b.Sections))
	for i, s := range b.Sections {
		out[i] = strings.TrimSpace(s.Name + ": " + strings.Join(s.Items, " "))
	}
	return out
}

func TestWatchlistsAnOwnerStartsWithBTCAndETHOfTheFirstSource(t *testing.T) {
	for name, tc := range map[string]struct {
		sources []string
		want    []string
	}{
		"fake on":       {[]string{"binance", "fake"}, []string{": fake:DEMO"}},
		"binance only":  {[]string{"binance"}, []string{": binance:BTCUSDT binance:ETHUSDT"}},
		"no BTC or ETH": {[]string{"kraken"}, []string{": kraken:SOL/USD"}},
	} {
		t.Run(name, func(t *testing.T) {
			store := newStore(t)
			if err := store.UpsertInstruments(t.Context(), []marketdata.Instrument{
				{Source: "binance", Symbol: "ETHBTC", Base: "ETH", Quote: "BTC", Status: marketdata.StatusActive, TickSize: 0.01},
				{Source: "binance", Symbol: "ETHUSDT", Base: "ETH", Quote: "USDT", Status: marketdata.StatusActive, TickSize: 0.01},
				{Source: "binance", Symbol: "BTCARS", Base: "BTC", Quote: "ARS", Status: marketdata.StatusActive, TickSize: 0.01},
				{Source: "binance", Symbol: "BTCSTUSDT", Base: "BTCST", Quote: "USDT", Status: marketdata.StatusActive, TickSize: 0.01},
				{Source: "binance", Symbol: "BTCUSDT", Base: "BTC", Quote: "USDT", Status: marketdata.StatusActive, TickSize: 0.01},
				{Source: "binance", Symbol: "ADAUSDT", Base: "ADA", Quote: "USDT", Status: marketdata.StatusActive, TickSize: 0.01},
				{Source: "kraken", Symbol: "SOL/USD", Status: marketdata.StatusActive, TickSize: 0.01},
			}); err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			New(mux, Services{Instruments: store, Sources: newSources(t, store, slog.New(slog.DiscardHandler), tc.sources...), Workspace: workspace.NewService(store, clock.System{}), Log: slog.New(slog.DiscardHandler)})
			var id string
			for range 2 {
				b := decode[struct {
					Items []struct{ ID, Name string }
				}](t, request(t, mux, http.MethodGet, "/api/v1/watchlists", "", nil))
				if len(b.Items) != 1 || b.Items[0].Name != "Watchlist" {
					t.Fatalf("watchlists = %+v, want one named Watchlist", b.Items)
				}
				id = b.Items[0].ID
			}
			got := decode[watchlistBody](t, request(t, mux, http.MethodGet, "/api/v1/watchlists/"+id, "", nil))
			if diff := cmp.Diff(tc.want, rows(got)); diff != "" {
				t.Errorf("rows (-want +got):\n%s", diff)
			}
		})
	}
}

func TestWatchlistsAreCreatedRenamedFilledAndDeleted(t *testing.T) {
	h := serve(t)
	rec := request(t, h, http.MethodPost, "/api/v1/watchlists", `{"id":"`+cryptoID+`","name":" Crypto "}`, nil)
	if rec.Code != http.StatusCreated || rec.Header().Get("ETag") != `"1"` {
		t.Fatalf("create = %d %q %s", rec.Code, rec.Header().Get("ETag"), rec.Body)
	}
	if got := decode[watchlistBody](t, rec); got.Name != "Crypto" || len(got.Sections) != 1 || len(got.Sections[0].Items) != 0 {
		t.Errorf("created = %+v, want an empty Crypto", got)
	}
	if rec := request(t, h, http.MethodPost, "/api/v1/watchlists", `{"id":"`+swingID+`","name":"CRYPTO"}`, nil); rec.Code != http.StatusConflict {
		t.Errorf("same name = %d, want 409", rec.Code)
	}

	items := `{"sections":[{"name":"","items":["binance:BTCUSDT"]},{"name":" Alts ","items":["binance:SOLUSDT","kraken:SOL/USD"]},{"name":"Empty","items":[]}]}`
	rec = request(t, h, http.MethodPut, "/api/v1/watchlists/"+cryptoID+"/items", items, map[string]string{"If-Match": `"1"`})
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"2"` {
		t.Fatalf("put items = %d %q %s", rec.Code, rec.Header().Get("ETag"), rec.Body)
	}
	want := []string{": binance:BTCUSDT", "Alts: binance:SOLUSDT kraken:SOL/USD", "Empty:"}
	if diff := cmp.Diff(want, rows(decode[watchlistBody](t, rec))); diff != "" {
		t.Errorf("rows (-want +got):\n%s", diff)
	}

	rec = request(t, h, http.MethodPatch, "/api/v1/watchlists/"+cryptoID, `{"name":"Coins"}`,
		map[string]string{"If-Match": `W/"2"`, "Content-Type": "application/merge-patch+json"})
	if got := decode[watchlistBody](t, rec); rec.Code != http.StatusOK || got.Name != "Coins" || got.Version != 3 {
		t.Errorf("rename = %d %+v", rec.Code, got)
	} else if diff := cmp.Diff(want, rows(got)); diff != "" {
		t.Errorf("rename kept rows (-want +got):\n%s", diff)
	}
	list := decode[struct{ Items []watchlistBody }](t, request(t, h, http.MethodGet, "/api/v1/watchlists", "", nil))
	if len(list.Items) != 1 || list.Items[0].Items != 3 {
		t.Errorf("list = %+v, want Coins with 3 instruments", list.Items)
	}

	if rec := request(t, h, http.MethodDelete, "/api/v1/watchlists/"+cryptoID, "", nil); rec.Code != http.StatusNoContent {
		t.Errorf("delete = %d %s", rec.Code, rec.Body)
	}
	if rec := request(t, h, http.MethodDelete, "/api/v1/watchlists/"+cryptoID, "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("delete again = %d, want 404", rec.Code)
	}
}

func TestWatchlistsAreChangedOnlyAtTheVersionStored(t *testing.T) {
	h := serve(t)
	request(t, h, http.MethodPost, "/api/v1/watchlists", `{"id":"`+cryptoID+`","name":"Crypto","sections":[{"name":"","items":["binance:BTCUSDT"]}]}`, nil)
	items := `{"sections":[{"name":"","items":[]}]}`
	if rec := request(t, h, http.MethodPut, "/api/v1/watchlists/"+cryptoID+"/items", items, nil); rec.Code != http.StatusPreconditionRequired {
		t.Errorf("without If-Match = %d, want 428", rec.Code)
	}
	rec := request(t, h, http.MethodPut, "/api/v1/watchlists/"+cryptoID+"/items", items, map[string]string{"If-Match": `"7"`})
	got := decode[watchlistBody](t, rec)
	if rec.Code != http.StatusPreconditionFailed || got.Watchlist == nil || got.Watchlist.Version != 1 ||
		len(got.Watchlist.Sections) != 1 || len(got.Watchlist.Sections[0].Items) != 1 {
		t.Errorf("stale = %d %s, want 412 with the stored watchlist", rec.Code, rec.Body)
	}
	rec = request(t, h, http.MethodPatch, "/api/v1/watchlists/"+cryptoID, `{"name":"x"}`,
		map[string]string{"If-Match": `"0"`, "Content-Type": "application/merge-patch+json"})
	if rec.Code != http.StatusPreconditionFailed {
		t.Errorf("stale rename = %d, want 412", rec.Code)
	}
}

func TestWatchlistsRefuseInvalidSections(t *testing.T) {
	h := serve(t)
	request(t, h, http.MethodPost, "/api/v1/watchlists", `{"id":"`+cryptoID+`","name":"Crypto"}`, nil)
	for name, tc := range map[string]struct{ sections, at string }{
		"the same instrument twice in a section":  {`[{"name":"","items":["binance:BTCUSDT","binance:BTCUSDT"]}]`, "body.sections[0].items[1]"},
		"a section named again whatever its case": {`[{"name":"","items":[]},{"name":"Alts","items":[]},{"name":" alts","items":[]}]`, "body.sections[2].name"},
		"an empty name after the first":           {`[{"name":"","items":[]},{"name":"  ","items":[]}]`, "body.sections[1].name"},
		"a name too long":                         {`[{"name":"","items":[]},{"name":"` + strings.Repeat("x", 81) + `","items":[]}]`, "body.sections[1].name"},
		"a key with no source":                    {`[{"name":"","items":["BTCUSDT"]}]`, "body.sections[0].items[0]"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := request(t, h, http.MethodPut, "/api/v1/watchlists/"+cryptoID+"/items", `{"sections":`+tc.sections+`}`, map[string]string{"If-Match": `"1"`})
			got := decode[watchlistBody](t, rec)
			if rec.Code != http.StatusUnprocessableEntity || len(got.Errors) == 0 || got.Errors[0].Location != tc.at {
				t.Errorf("= %d %s, want 422 at %s", rec.Code, rec.Body, tc.at)
			}
		})
	}
	// The same instrument in two sections is allowed, and a first section with
	// a name gets an empty one before it.
	rec := request(t, h, http.MethodPut, "/api/v1/watchlists/"+cryptoID+"/items",
		`{"sections":[{"name":"A","items":["binance:BTCUSDT"]},{"name":"B","items":["binance:BTCUSDT"]}]}`, map[string]string{"If-Match": `"1"`})
	if diff := cmp.Diff([]string{":", "A: binance:BTCUSDT", "B: binance:BTCUSDT"}, rows(decode[watchlistBody](t, rec))); diff != "" {
		t.Errorf("rows (-want +got):\n%s", diff)
	}
}

func TestAnOwnersFirstScreenOpensASourcesWellKnownPairsWhenItsCatalogueIsEmpty(t *testing.T) {
	store := newStore(t)
	mux := http.NewServeMux()
	New(mux, Services{Instruments: store, Sources: newSources(t, store, slog.New(slog.DiscardHandler), "binance"), Workspace: workspace.NewService(store, clock.System{}), Log: slog.New(slog.DiscardHandler)})

	lists := decode[struct{ Items []struct{ ID string } }](t, request(t, mux, http.MethodGet, "/api/v1/watchlists", "", nil))
	if len(lists.Items) != 1 {
		t.Fatalf("watchlists = %+v, want one", lists.Items)
	}
	got := decode[watchlistBody](t, request(t, mux, http.MethodGet, "/api/v1/watchlists/"+lists.Items[0].ID, "", nil))
	if diff := cmp.Diff([]string{": binance:BTCUSDT binance:ETHUSDT"}, rows(got)); diff != "" {
		t.Errorf("first watchlist (-want +got):\n%s", diff)
	}
	layouts := decode[struct{ Items []layoutBody }](t, request(t, mux, http.MethodGet, "/api/v1/layouts", "", nil))
	if len(layouts.Items) != 1 || !strings.Contains(string(layouts.Items[0].Doc), `"instrument":"binance:BTCUSDT"`) {
		t.Errorf("first layout = %+v, want one on binance:BTCUSDT", layouts.Items)
	}
}
