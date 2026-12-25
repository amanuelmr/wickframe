// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
	"github.com/amanuelmr/wickframe/internal/store/sqlite"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// apiSource is a connector whose test answer is set by its settings' mode:
// "" lists BTCUSD with a recent bar, "down" fails to list, "slow" lists but
// waits for the request to end for a bar.
type apiSource struct {
	marketdata.Connector
	info marketdata.ConnectorInfo
	mode string
}

func (c apiSource) Info() marketdata.ConnectorInfo { return c.info }

func (c apiSource) Instruments(context.Context) ([]marketdata.Instrument, error) {
	if c.mode == "down" {
		return nil, errors.New("503 Service Unavailable")
	}
	return []marketdata.Instrument{
		{Symbol: "ETHBTC", Base: "ETH", Status: marketdata.StatusActive},
		{Symbol: "BTCUSD", Base: "BTC", Status: marketdata.StatusActive},
		{Symbol: "OLD", Status: marketdata.StatusDelisted},
	}, nil
}

func (c apiSource) History(ctx context.Context, req marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	if c.mode == "slow" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	t := req.To - req.To%60_000 - 60_000
	return []marketdata.Candle{{T: t, O: 1, H: 1, L: 1, C: 1}}, nil
}

func sourceType(id, name string, settings ...marketdata.Setting) marketdata.ConnectorType {
	info := marketdata.ConnectorInfo{
		ID: id, Name: name, TermsURL: "https://example.org/" + id, Freshness: marketdata.FreshnessRealtime,
		NativeTimeframes: []marketdata.Timeframe{marketdata.TF1m},
	}
	return marketdata.ConnectorType{Info: info, Settings: settings, New: func(settings, _ map[string]string) (marketdata.Connector, error) {
		return apiSource{info: info, mode: settings["mode"]}, nil
	}}
}

// apiTypes are the connector types of the API tests; keyed has a required
// secret API key, the only kind of type that has credentials.
var apiTypes = []marketdata.ConnectorType{
	sourceType("binance", "Binance"), sourceType("fake", "Fake market"), sourceType("kraken", "Kraken"),
	sourceType("keyed", "Keyed", marketdata.Setting{ID: "mode", Title: "Mode", Options: []string{"up", "down", "slow"}},
		marketdata.Setting{ID: "apiKey", Title: "API key", Secret: true, Required: true}),
}

// newSources returns a SourceService over store with a source of each of
// seed, whose registry is not run, so nothing streams.
func newSources(t *testing.T, store *sqlite.Store, log *slog.Logger, seed ...string) *marketdata.SourceService {
	t.Helper()
	keys, err := secret.NewKeyring(secret.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	var svc *marketdata.SourceService
	// The registry syncs catalogues into a store of its own, so the instruments
	// a test stores stay as it stored them.
	reg := marketdata.NewRegistry(t.Context(), func(s marketdata.Source) (marketdata.Connector, error) { return svc.Build(s) },
		newStore(t), nil, bus.New[marketdata.StreamState](), clock.System{}, log)
	svc = marketdata.NewSourceService(store, keys, apiTypes, reg, clock.System{}, log)
	if err := svc.Start(t.Context(), seed, false); err != nil {
		t.Fatal(err)
	}
	return svc
}

// serveSources returns the API over a new store with sources of seed, and
// what it logs.
func serveSources(t *testing.T, seed ...string) (http.Handler, *sqlite.Store, *bytes.Buffer) {
	t.Helper()
	store := newStore(t)
	var logs bytes.Buffer
	log, err := logx.New(&logs, logx.FormatJSON, slog.LevelDebug)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	New(mux, Services{Instruments: store, Sources: newSources(t, store, log, seed...), Workspace: workspace.NewService(store, clock.System{}), Log: log})
	return mux, store, &logs
}

func TestSourcesListsEverySourceWithItsTermsAndStatus(t *testing.T) {
	h, _, _ := serveSources(t, "fake", "binance")
	got := decode[sourceList](t, request(t, h, http.MethodGet, "/api/v1/sources", "", nil))
	if len(got.Items) != 2 {
		t.Fatalf("sources = %+v, want binance and fake", got.Items)
	}
	b := got.Items[0]
	b.ID, b.CreatedAt, b.UpdatedAt = "", time.Time{}, time.Time{}
	want := source{
		Slug: "binance", Connector: "binance", Name: "Binance", TermsURL: "https://example.org/binance", Freshness: "realtime",
		Enabled: true, Settings: map[string]string{}, Credentials: map[string]secretState{}, Status: sourceStatus{State: "connected"}, Version: 1,
	}
	if diff := cmp.Diff(want, b); diff != "" {
		t.Errorf("binance (-want +got):\n%s", diff)
	}
}

func TestConnectorsDescribeTheirSettingsWithSecretsWriteOnly(t *testing.T) {
	h, _, _ := serveSources(t)
	got := decode[struct{ Items []connectorType }](t, request(t, h, http.MethodGet, "/api/v1/connectors", "", nil))
	ids := make([]string, len(got.Items))
	var keyed connectorType
	for i, c := range got.Items {
		ids[i] = c.ID
		if c.ID == "keyed" {
			keyed = c
		}
	}
	if !cmp.Equal(ids, []string{"binance", "fake", "keyed", "kraken"}) {
		t.Errorf("connectors = %v", ids)
	}
	schema, _ := json.Marshal(keyed.Settings)
	want := `{"additionalProperties":false,"properties":{"apiKey":{"title":"API key","type":"string","writeOnly":true},"mode":{"enum":["up","down","slow"],"title":"Mode","type":"string"}},"required":["apiKey"],"type":"object"}`
	if string(schema) != want {
		t.Errorf("keyed settings schema\n got %s\nwant %s", schema, want)
	}
}

func TestASourcesCredentialsAreWriteOnlyAndNeverLogged(t *testing.T) {
	const key = "wf-test-key-abcdefgh1234"
	h, _, logs := serveSources(t)
	resp := request(t, h, http.MethodPost, "/api/v1/sources", `{"connector":"keyed","name":"Mine","settings":{"mode":"down"},"credentials":{"apiKey":"`+key+`"}}`, nil)
	if resp.Code != http.StatusCreated || resp.Header().Get("ETag") != `"1"` {
		t.Fatalf("create = %d %s, want 201 with ETag \"1\"", resp.Code, resp.Body)
	}
	src := decode[source](t, resp)
	if !cmp.Equal(src.Credentials, map[string]secretState{"apiKey": {Configured: true, Last4: "1234"}}) || src.Slug != "keyed" {
		t.Errorf("created %+v, want slug keyed and the key configured with its last 4", src)
	}
	all := make([]string, 0, 5)
	for _, path := range []string{"/api/v1/sources", "/api/v1/sources/" + src.ID} {
		all = append(all, request(t, h, http.MethodGet, path, "", nil).Body.String())
	}
	all = append(all, request(t, h, http.MethodPost, "/api/v1/sources/"+src.ID+":test", "", nil).Body.String())
	all = append(all, request(t, h, http.MethodPatch, "/api/v1/sources/"+src.ID, `{"name":"Renamed"}`,
		map[string]string{"If-Match": `"1"`, "Content-Type": "application/merge-patch+json"}).Body.String())
	all = append(all, logs.String())
	for _, out := range all {
		if strings.Contains(out, "abcdefgh") {
			t.Errorf("the API key is in %s", out)
		}
	}
}

func TestPatchingASourceNeedsItsVersionAndKeepsItsConnectorAndSlug(t *testing.T) {
	h, _, _ := serveSources(t, "kraken")
	src := decode[sourceList](t, request(t, h, http.MethodGet, "/api/v1/sources", "", nil)).Items[0]
	path := "/api/v1/sources/" + src.ID
	patch := func(body, version string) *httptest.ResponseRecorder {
		hs := map[string]string{"Content-Type": "application/merge-patch+json"}
		if version != "" {
			hs["If-Match"] = version
		}
		return request(t, h, http.MethodPatch, path, body, hs)
	}
	for _, tt := range []struct {
		body, version string
		want          int
	}{
		{`{"enabled":false}`, "", http.StatusPreconditionRequired},
		{`{"connector":"binance"}`, `"1"`, http.StatusUnprocessableEntity},
		{`{"slug":"other"}`, `"1"`, http.StatusUnprocessableEntity},
		{`{"settings":{"region":"eu"}}`, `"1"`, http.StatusUnprocessableEntity},
		{`{"enabled":false,"slug":"kraken"}`, `"1"`, http.StatusOK},
		{`{"enabled":true}`, `"1"`, http.StatusPreconditionFailed},
	} {
		if resp := patch(tt.body, tt.version); resp.Code != tt.want {
			t.Errorf("PATCH %s at %q = %d %s, want %d", tt.body, tt.version, resp.Code, resp.Body, tt.want)
		}
	}
	got := decode[source](t, request(t, h, http.MethodGet, path, "", nil))
	if got.Enabled || got.Status.State != "disabled" || got.Version != 2 {
		t.Errorf("after disabling: %+v, want disabled at version 2", got)
	}
	stale := decode[sourceConflict](t, patch(`{"enabled":true}`, `"1"`))
	if stale.Source.Version != 2 {
		t.Errorf("412 body holds version %d, want the stored 2", stale.Source.Version)
	}
}

func TestASourceTestNamesTheStepThatFailedOrRanOutOfTime(t *testing.T) {
	h, _, _ := serveSources(t)
	create := func(mode string) string {
		t.Helper()
		resp := request(t, h, http.MethodPost, "/api/v1/sources", `{"connector":"keyed","settings":{"mode":"`+mode+`"},"credentials":{"apiKey":"k"}}`, nil)
		return decode[source](t, resp).ID
	}
	ok := decode[sourceTest](t, request(t, h, http.MethodPost, "/api/v1/sources/"+create("")+":test", "", nil))
	if !ok.OK || ok.Instruments != 2 || ok.Symbol != "BTCUSD" || ok.CandleT == 0 {
		t.Errorf("test of a working source = %+v, want 2 instruments and a bar of BTCUSD", ok)
	}
	down := request(t, h, http.MethodPost, "/api/v1/sources/"+create("down")+":test", "", nil)
	if p := decode[Problem](t, down); down.Code != http.StatusBadGateway || p.Detail != "instruments: 503 Service Unavailable" {
		t.Errorf("test of a failing source = %d %+v, want 502 naming the instruments step", down.Code, p)
	}
	defer func(d time.Duration) { sourceTestTimeout = d }(sourceTestTimeout)
	sourceTestTimeout = 10 * time.Millisecond
	slow := request(t, h, http.MethodPost, "/api/v1/sources/"+create("slow")+":test", "", nil)
	if slow.Code != http.StatusGatewayTimeout {
		t.Errorf("test of a source that does not answer = %d %s, want 504", slow.Code, slow.Body)
	}
	if resp := request(t, h, http.MethodPost, "/api/v1/sources/"+create("")+":other", "", nil); resp.Code != http.StatusNotFound {
		t.Errorf("POST of an unknown verb = %d, want 404", resp.Code)
	}
}

func TestASlugIsTakenAgainOnlyByASourceOfItsConnector(t *testing.T) {
	h, _, _ := serveSources(t, "kraken")
	kraken := decode[sourceList](t, request(t, h, http.MethodGet, "/api/v1/sources", "", nil)).Items[0]
	if resp := request(t, h, http.MethodPost, "/api/v1/sources", `{"connector":"kraken","slug":"kraken"}`, nil); resp.Code != http.StatusConflict {
		t.Errorf("a second source with slug kraken = %d, want 409", resp.Code)
	}
	if resp := request(t, h, http.MethodDelete, "/api/v1/sources/"+kraken.ID, "", nil); resp.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", resp.Code, resp.Body)
	}
	resp := request(t, h, http.MethodPost, "/api/v1/sources", `{"connector":"binance","slug":"kraken"}`, nil)
	if p := decode[Problem](t, resp); resp.Code != http.StatusConflict || !strings.Contains(p.Detail, `"kraken"`) {
		t.Errorf("a binance source with the deleted kraken's slug = %d %+v, want 409 naming the slug", resp.Code, p)
	}
	if resp := request(t, h, http.MethodPost, "/api/v1/sources", `{"connector":"kraken","slug":"kraken"}`, nil); resp.Code != http.StatusCreated {
		t.Errorf("a kraken source with the deleted kraken's slug = %d %s, want 201", resp.Code, resp.Body)
	}
}

func TestDeletingASourceInUseNeedsForce(t *testing.T) {
	h, store, _ := serveSources(t, "fake", "kraken")
	ws := workspace.NewService(store, clock.System{})
	if _, err := ws.CreateWatchlist(t.Context(), identity.PersonalOwner, workspace.Watchlist{
		Name: "Crypto", Sections: []workspace.Section{{Items: []string{"fake:DEMO", "kraken:XBT/USD"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.CreateLayout(t.Context(), identity.PersonalOwner, workspace.Layout{Name: "Kraken", Doc: workspace.FirstDoc("kraken:XBT/USD")}, nil); err != nil {
		t.Fatal(err)
	}
	all := decode[sourceList](t, request(t, h, http.MethodGet, "/api/v1/sources", "", nil)).Items
	kraken := "/api/v1/sources/" + all[1].ID
	resp := request(t, h, http.MethodDelete, kraken, "", nil)
	p := decode[Problem](t, resp)
	uses := make([]string, len(p.Errors))
	for i, e := range p.Errors {
		uses[i] = e.Location + " " + e.Value.(string)
	}
	if resp.Code != http.StatusConflict || !cmp.Equal(uses, []string{"watchlists Crypto", "layouts Kraken"}) {
		t.Errorf("delete of a source in use = %d %v, want 409 naming the watchlist and layout", resp.Code, uses)
	}
	if resp := request(t, h, http.MethodDelete, kraken+"?force=true", "", nil); resp.Code != http.StatusNoContent {
		t.Errorf("forced delete = %d %s, want 204", resp.Code, resp.Body)
	}
	if resp := request(t, h, http.MethodGet, kraken, "", nil); resp.Code != http.StatusNotFound {
		t.Errorf("deleted source = %d, want 404", resp.Code)
	}
}
