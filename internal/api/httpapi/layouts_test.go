// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

const (
	swingID = "019b3a00-0000-7000-8000-0000000000a1"
	dayID   = "019b3a00-0000-7000-8000-0000000000a2"
	doc     = `{"panes":[{"instrument":"binance:BTCUSDT","tf":"4h","type":"line","volume":false,"indicators":[{"id":"sma","params":{"length":20}}],"range":{"from":1767225600000,"to":1767312000000}}]}`
)

func request(t *testing.T, h http.Handler, method, target, body string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type layoutBody struct {
	Type     string          `json:"type"`
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Doc      json.RawMessage `json:"doc"`
	Default  bool            `json:"default"`
	Drawings int             `json:"drawings"`
	Version  int             `json:"version"`
	Layout   *layoutBody     `json:"layout"`
	Errors   []struct {
		Location string `json:"location"`
	} `json:"errors"`
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
	}
	return v
}

func createLayout(t *testing.T, h http.Handler, id, name string, extra string) layoutBody {
	t.Helper()
	rec := request(t, h, http.MethodPost, "/api/v1/layouts", `{"id":"`+id+`","name":"`+name+`","doc":`+doc+extra+`}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create %s = %d %s", name, rec.Code, rec.Body)
	}
	return decode[layoutBody](t, rec)
}

func layoutNames(t *testing.T, h http.Handler) []string {
	t.Helper()
	b := decode[struct{ Items []layoutBody }](t, request(t, h, http.MethodGet, "/api/v1/layouts", "", nil))
	out := make([]string, len(b.Items))
	for i, l := range b.Items {
		out[i] = l.Name
		if l.Default {
			out[i] += "*"
		}
	}
	return out
}

func TestLayoutsAnOwnerStartsWithOneOpenOnAConfiguredSource(t *testing.T) {
	for name, tc := range map[string]struct {
		sources []string
		want    string
	}{
		"fake on":      {[]string{"binance", "fake"}, "fake:DEMO"},
		"binance only": {[]string{"binance"}, "binance:BTCUSDT"},
	} {
		t.Run(name, func(t *testing.T) {
			store := newStore(t)
			if err := store.UpsertInstruments(t.Context(), []marketdata.Instrument{
				{Source: "binance", Symbol: "ETHUSDT", Status: marketdata.StatusActive, TickSize: 0.01},
				{Source: "binance", Symbol: "BTCUSDT", Status: marketdata.StatusActive, TickSize: 0.01},
			}); err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			New(mux, Services{Instruments: store, Sources: newSources(t, store, slog.New(slog.DiscardHandler), tc.sources...), Workspace: workspace.NewService(store, clock.System{}), Alerts: alert.NewService(store, clock.System{}, func(id.ID) {}), Log: slog.New(slog.DiscardHandler)})
			for range 2 {
				b := decode[struct{ Items []layoutBody }](t, request(t, mux, http.MethodGet, "/api/v1/layouts", "", nil))
				if len(b.Items) != 1 || b.Items[0].Name != "Untitled" || !b.Items[0].Default ||
					!strings.Contains(string(b.Items[0].Doc), `"instrument":"`+tc.want+`"`) {
					t.Fatalf("layouts = %+v, want one default Untitled on %s", b.Items, tc.want)
				}
			}
		})
	}
}

func TestLayoutsAreCreatedReadAndPagedByName(t *testing.T) {
	h := serve(t)
	created := createLayout(t, h, swingID, "Swing BTC", `,"default":true`)
	if created.Version != 1 || !created.Default {
		t.Errorf("created = %+v", created)
	}
	rec := request(t, h, http.MethodGet, "/api/v1/layouts/"+swingID, "", nil)
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("ETag = %q, want \"1\"", got)
	}
	if got := decode[layoutBody](t, rec); compactJSON(t, got.Doc) != compactJSON(t, []byte(doc)) {
		t.Errorf("doc = %s, want %s", got.Doc, doc)
	}
	createLayout(t, h, dayID, "day", "")
	if diff := cmp.Diff([]string{"day", "Swing BTC*"}, layoutNames(t, h)); diff != "" {
		t.Errorf("layouts (-want +got):\n%s", diff)
	}
	first := decode[struct {
		Items         []layoutBody
		NextPageToken string
	}](t, request(t, h, http.MethodGet, "/api/v1/layouts?pageSize=1", "", nil))
	rest := decode[struct {
		Items         []layoutBody
		NextPageToken string
	}](t, request(t, h, http.MethodGet, "/api/v1/layouts?pageSize=1&pageToken="+first.NextPageToken, "", nil))
	if len(first.Items) != 1 || first.Items[0].Name != "day" || len(rest.Items) != 1 || rest.Items[0].Name != "Swing BTC" || rest.NextPageToken != "" {
		t.Errorf("pages = %+v then %+v", first, rest)
	}
	if code := request(t, h, http.MethodGet, "/api/v1/layouts/019b3a00-0000-7000-8000-0000000000ff", "", nil).Code; code != http.StatusNotFound {
		t.Errorf("unknown layout = %d, want 404", code)
	}
}

func TestLayoutsNamesAreUniqueWhateverTheirCase(t *testing.T) {
	h := serve(t)
	createLayout(t, h, swingID, "Swing BTC", "")
	rec := request(t, h, http.MethodPost, "/api/v1/layouts", `{"id":"`+dayID+`","name":" swing btc ","doc":`+doc+`}`, nil)
	if b := decode[layoutBody](t, rec); rec.Code != http.StatusConflict || b.Type != "urn:wickframe:problem:conflict" || len(b.Errors) != 1 || b.Errors[0].Location != "body.name" {
		t.Errorf("same name = %d %s, want 409 at body.name", rec.Code, rec.Body)
	}
	for name, body := range map[string]string{
		"too long":       `{"id":"` + dayID + `","name":"` + strings.Repeat("x", 81) + `","doc":` + doc + `}`,
		"only spaces":    `{"id":"` + dayID + `","name":"   ","doc":` + doc + `}`,
		"control":        `{"id":"` + dayID + `","name":"a\tb","doc":` + doc + `}`,
		"two panes":      `{"id":"` + dayID + `","name":"Day","doc":{"panes":[]}}`,
		"bad timeframe":  `{"id":"` + dayID + `","name":"Day","doc":` + strings.Replace(doc, `"4h"`, `"5h"`, 1) + `}`,
		"bad instrument": `{"id":"` + dayID + `","name":"Day","doc":` + strings.Replace(doc, `binance:BTCUSDT`, `BTCUSDT`, 1) + `}`,
	} {
		if code := request(t, h, http.MethodPost, "/api/v1/layouts", body, nil).Code; code != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d, want 422", name, code)
		}
	}
}

func TestLayoutsAreChangedOnlyAtTheVersionStored(t *testing.T) {
	h := serve(t)
	createLayout(t, h, swingID, "Swing", "")
	patch := func(body, ifMatch string) *httptest.ResponseRecorder {
		header := map[string]string{"Content-Type": "application/merge-patch+json"}
		if ifMatch != "" {
			header["If-Match"] = ifMatch
		}
		return request(t, h, http.MethodPatch, "/api/v1/layouts/"+swingID, body, header)
	}
	rec := patch(`{"name":"Swing BTC","doc":{"panes":[{"instrument":"binance:ETHUSDT","tf":"1h","type":"candles","volume":true,"indicators":[]}]}}`, `"1"`)
	if b := decode[layoutBody](t, rec); rec.Code != http.StatusOK || b.Name != "Swing BTC" || b.Version != 2 || !strings.Contains(string(b.Doc), "ETHUSDT") || rec.Header().Get("ETag") != `"2"` {
		t.Fatalf("patch = %d %s", rec.Code, rec.Body)
	}
	rec = patch(`{"name":"Stale"}`, `"1"`)
	if b := decode[layoutBody](t, rec); rec.Code != http.StatusPreconditionFailed || b.Layout == nil || b.Layout.Name != "Swing BTC" || b.Layout.Version != 2 {
		t.Errorf("stale patch = %d %s, want 412 with the layout as stored", rec.Code, rec.Body)
	}
	if code := patch(`{"name":"No version"}`, "").Code; code != http.StatusPreconditionRequired {
		t.Errorf("patch without If-Match = %d, want 428", code)
	}
	createLayout(t, h, dayID, "Day", "")
	if code := patch(`{"name":"DAY"}`, `"2"`).Code; code != http.StatusConflict {
		t.Errorf("rename to a name used = %d, want 409", code)
	}
	if code := patch(`{"default":true}`, `"2"`).Code; code != http.StatusOK {
		t.Errorf("make default = %d", code)
	}
	if diff := cmp.Diff([]string{"Day", "Swing BTC*"}, layoutNames(t, h)); diff != "" {
		t.Errorf("layouts (-want +got):\n%s", diff)
	}
	if code := patch(`{"default":false}`, `"3"`).Code; code != http.StatusUnprocessableEntity {
		t.Errorf("unset default = %d, want 422", code)
	}
}

func TestLayoutsAreDeletedWithTheirDrawingsButNeverTheLast(t *testing.T) {
	h := serve(t)
	first := firstLayout(t, h)
	createLayout(t, h, swingID, "Swing", `,"default":true`)
	if code, b := send(t, h, http.MethodPost, "/api/v1/drawings:batchUpdate", `{"layout":"`+swingID+`","instrument":"binance:BTCUSDT","upserts":[`+trendLine(0)+`]}`); code != http.StatusOK {
		t.Fatalf("draw = %d %+v", code, b)
	}
	if got := decode[layoutBody](t, request(t, h, http.MethodGet, "/api/v1/layouts/"+swingID, "", nil)); got.Drawings != 1 {
		t.Errorf("drawings = %d, want 1", got.Drawings)
	}
	// The default, which the client has open.
	if code := request(t, h, http.MethodDelete, "/api/v1/layouts/"+swingID, "", nil).Code; code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	if diff := cmp.Diff([]string{"Untitled*"}, layoutNames(t, h)); diff != "" {
		t.Errorf("layouts (-want +got):\n%s", diff)
	}
	if _, b := send(t, h, http.MethodGet, "/api/v1/drawings?layout="+swingID+"&instrument=binance:BTCUSDT", ""); len(b.Items) != 0 {
		t.Errorf("the deleted layout's drawings are still listed: %+v", b.Items)
	}
	if code := request(t, h, http.MethodDelete, "/api/v1/layouts/"+swingID, "", nil).Code; code != http.StatusNotFound {
		t.Errorf("delete again = %d, want 404", code)
	}
	rec := request(t, h, http.MethodDelete, "/api/v1/layouts/"+first, "", nil)
	if b := decode[layoutBody](t, rec); rec.Code != http.StatusConflict || b.Type != "urn:wickframe:problem:conflict" {
		t.Errorf("delete the last = %d %s, want 409", rec.Code, rec.Body)
	}
}

func TestLayoutsSaveAsCopiesTheDrawings(t *testing.T) {
	h := serve(t)
	from := firstLayout(t, h)
	if code, b := send(t, h, http.MethodPost, "/api/v1/drawings:batchUpdate", `{"layout":"`+from+`","instrument":"binance:BTCUSDT","upserts":[`+trendLine(0)+`]}`); code != http.StatusOK {
		t.Fatalf("draw = %d %+v", code, b)
	}
	copied := createLayout(t, h, swingID, "Copy", `,"copyDrawingsFrom":"`+from+`"`)
	if copied.Drawings != 1 {
		t.Errorf("copy has %d drawings, want 1", copied.Drawings)
	}
	_, b := send(t, h, http.MethodGet, "/api/v1/drawings?layout="+swingID+"&instrument=binance:BTCUSDT", "")
	if len(b.Items) != 1 || b.Items[0].ID == lineID || b.Items[0].Version != 1 {
		t.Errorf("copied drawings = %+v, want one with a new ID", b.Items)
	}
	rec := request(t, h, http.MethodPost, "/api/v1/layouts", `{"id":"`+dayID+`","name":"Day","doc":`+doc+`,"copyDrawingsFrom":"019b3a00-0000-7000-8000-0000000000ff"}`, nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("copy from an unknown layout = %d, want 404", rec.Code)
	}
}

func compactJSON(t *testing.T, b []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(v)
	return string(out)
}

func TestLayoutsKeepEachPanesScale(t *testing.T) {
	h := serve(t)
	createLayout(t, h, swingID, "Swing", "")
	patch := func(doc string) *httptest.ResponseRecorder {
		header := map[string]string{"Content-Type": "application/merge-patch+json", "If-Match": `"1"`}
		return request(t, h, http.MethodPatch, "/api/v1/layouts/"+swingID, `{"doc":{"panes":[`+doc+`]}}`, header)
	}
	scaled := `{"instrument":"binance:ETHUSDT","tf":"1h","type":"candles","volume":true,"scale":"log","indicators":[{"id":"rsi","params":{},"scale":"percent"}]}`
	if code := patch(strings.Replace(scaled, `"log"`, `"logarithmic"`, 1)).Code; code != http.StatusUnprocessableEntity {
		t.Errorf("an unknown scale = %d, want 422", code)
	}
	rec := patch(scaled)
	b := decode[layoutBody](t, rec)
	if rec.Code != http.StatusOK || !strings.Contains(string(b.Doc), `"scale":"log"`) || !strings.Contains(string(b.Doc), `"scale":"percent"`) {
		t.Fatalf("patch = %d %s, want both scales kept", rec.Code, rec.Body)
	}
}

func TestLayoutsKeepAGridOfChartsAndWhatTheyShare_FRCHART09(t *testing.T) {
	h := serve(t)
	createLayout(t, h, swingID, "Grid", "")
	patch := func(doc string) *httptest.ResponseRecorder {
		header := map[string]string{"Content-Type": "application/merge-patch+json", "If-Match": `"1"`}
		return request(t, h, http.MethodPatch, "/api/v1/layouts/"+swingID, `{"doc":`+doc+`}`, header)
	}
	p := `{"instrument":"binance:ETHUSDT","tf":"1h","type":"candles","volume":true,"indicators":[]}`
	if code := patch(`{"grid":"2x2","panes":[` + p + `,` + p + `]}`).Code; code != http.StatusUnprocessableEntity {
		t.Errorf("a 2x2 grid of two charts = %d, want 422", code)
	}
	rec := patch(`{"grid":"2x2","sync":{"crosshair":true,"interval":true},"panes":[` + strings.Repeat(p+`,`, 3) + p + `]}`)
	b := decode[layoutBody](t, rec)
	if rec.Code != http.StatusOK || !strings.Contains(string(b.Doc), `"grid":"2x2"`) ||
		!strings.Contains(string(b.Doc), `"sync":{"crosshair":true,"interval":true}`) || strings.Count(string(b.Doc), `"instrument"`) != 4 {
		t.Fatalf("patch = %d %s, want the 2x2 grid of four charts and its sync kept", rec.Code, rec.Body)
	}
}
