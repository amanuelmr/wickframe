// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	lineID = "019b3a00-0000-7000-8000-000000000001"
	textID = "019b3a00-0000-7000-8000-000000000002"
)

func trendLine(version int) string {
	return `{"id":"` + lineID + `","tool":"trend_line","anchors":[{"t":1767225600000,"p":100},{"t":1767229200000,"p":105.5}],` +
		`"style":{"color":"series-2","width":2,"dash":true},"v":1,"z":0,"locked":false,"hidden":false,"version":` + strconv.Itoa(version) + `}`
}

type drawingsBody struct {
	Type  string `json:"type"`
	Items []struct {
		ID      string `json:"id"`
		Tool    string `json:"tool"`
		Text    string `json:"text"`
		Version int    `json:"version"`
	} `json:"items"`
}

func send(t *testing.T, h http.Handler, method, target, body string) (int, drawingsBody) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var b drawingsBody
	if rec.Code < 500 {
		if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
			t.Fatalf("%s %s = %d %s", method, target, rec.Code, rec.Body)
		}
	}
	return rec.Code, b
}

// firstLayout returns the ID of the layout an owner starts with.
func firstLayout(t *testing.T, h http.Handler) string {
	t.Helper()
	rec := request(t, h, http.MethodGet, "/api/v1/layouts", "", nil)
	var b struct {
		Items []struct{ ID string } `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || len(b.Items) != 1 {
		t.Fatalf("layouts = %d %s", rec.Code, rec.Body)
	}
	return b.Items[0].ID
}

func summarise(b drawingsBody) []string {
	out := make([]string, 0, len(b.Items))
	for _, d := range b.Items {
		out = append(out, d.Tool+" v"+strconv.Itoa(d.Version))
	}
	return out
}

func TestDrawingsAreChangedInABatchAndListedPerInstrument(t *testing.T) {
	store := newStore(t)
	h := handler(store, store, nil)
	lay := firstLayout(t, h)
	batch := `{"layout":"` + lay + `","instrument":"binance:BTCUSDT","upserts":[` + trendLine(0) + `,{"id":"` + textID +
		`","tool":"text","anchors":[{"t":1767225600000,"p":101}],"style":{"color":"ink","width":1,"dash":false},"text":"<b>buy</b>","v":1,"z":1,"locked":true,"hidden":false,"version":0}]}`
	code, b := send(t, h, http.MethodPost, "/api/v1/drawings:batchUpdate", batch)
	if code != http.StatusOK {
		t.Fatalf("batchUpdate = %d %+v", code, b)
	}
	if diff := cmp.Diff([]string{"trend_line v1", "text v1"}, summarise(b)); diff != "" {
		t.Errorf("batchUpdate items (-want +got):\n%s", diff)
	}
	if b.Items[1].Text != "<b>buy</b>" {
		t.Errorf("text = %q, want it as sent", b.Items[1].Text)
	}
	_, b = send(t, h, http.MethodGet, "/api/v1/drawings?layout="+lay+"&instrument=binance:BTCUSDT", "")
	if diff := cmp.Diff([]string{"trend_line v1", "text v1"}, summarise(b)); diff != "" {
		t.Errorf("list (-want +got):\n%s", diff)
	}
	if _, b = send(t, h, http.MethodGet, "/api/v1/drawings?layout="+lay+"&instrument=binance:ETHUSDT", ""); len(b.Items) != 0 {
		t.Errorf("another instrument lists %+v", b.Items)
	}

	code, b = send(t, h, http.MethodPost, "/api/v1/drawings:batchUpdate",
		`{"layout":"`+lay+`","instrument":"binance:BTCUSDT","upserts":[`+trendLine(1)+`],"deletes":[{"id":"`+textID+`","version":1}]}`)
	if code != http.StatusOK {
		t.Fatalf("second batchUpdate = %d %+v", code, b)
	}
	if diff := cmp.Diff([]string{"trend_line v2"}, summarise(b)); diff != "" {
		t.Errorf("after update and delete (-want +got):\n%s", diff)
	}
}

func TestDrawingsAStaleChangeIsAConflictThatReturnsTheStoredDrawings(t *testing.T) {
	store := newStore(t)
	h := handler(store, store, nil)
	lay := firstLayout(t, h)
	create := `{"layout":"` + lay + `","instrument":"binance:BTCUSDT","upserts":[` + trendLine(0) + `]}`
	if code, b := send(t, h, http.MethodPost, "/api/v1/drawings:batchUpdate", create); code != http.StatusOK {
		t.Fatalf("create = %d %+v", code, b)
	}
	for name, body := range map[string]string{
		"create again": create,
		"stale update": `{"layout":"` + lay + `","instrument":"binance:BTCUSDT","upserts":[` + trendLine(3) + `]}`,
		"stale delete": `{"layout":"` + lay + `","instrument":"binance:BTCUSDT","deletes":[{"id":"` + lineID + `","version":2}]}`,
	} {
		code, b := send(t, h, http.MethodPost, "/api/v1/drawings:batchUpdate", body)
		if code != http.StatusConflict || b.Type != "urn:wickframe:problem:conflict" {
			t.Errorf("%s = %d %q, want 409 conflict", name, code, b.Type)
		}
		if diff := cmp.Diff([]string{"trend_line v1"}, summarise(b)); diff != "" {
			t.Errorf("%s: conflict items (-want +got):\n%s", name, diff)
		}
	}
}

func TestDrawingsRejectAnInvalidDrawing(t *testing.T) {
	store := newStore(t)
	h := handler(store, store, nil)
	lay := firstLayout(t, h)
	for name, upsert := range map[string]string{
		"one anchor for a line": strings.Replace(trendLine(0), `,{"t":1767229200000,"p":105.5}`, "", 1),
		"long text":             strings.Replace(trendLine(0), `"v":1`, `"text":"`+strings.Repeat("é", 501)+`","v":1`, 1),
		"unknown colour":        strings.Replace(trendLine(0), "series-2", "#ff0000", 1),
		"not a UUID":            strings.Replace(trendLine(0), lineID, "42", 1),
		"newer schema":          strings.Replace(trendLine(0), `"v":1`, `"v":2`, 1),
	} {
		code, _ := send(t, h, http.MethodPost, "/api/v1/drawings:batchUpdate", `{"layout":"`+lay+`","instrument":"binance:BTCUSDT","upserts":[`+upsert+`]}`)
		if code != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d, want 422", name, code)
		}
	}
	if code, _ := send(t, h, http.MethodPost, "/api/v1/drawings:batchUpdate", `{"layout":"`+lay+`","instrument":"BTCUSDT","upserts":[`+trendLine(0)+`]}`); code != http.StatusUnprocessableEntity {
		t.Errorf("no source in the instrument key = %d, want 422", code)
	}
	unknown := `{"layout":"019b3a00-0000-7000-8000-0000000000ff","instrument":"binance:BTCUSDT","upserts":[` + trendLine(0) + `]}`
	if code, _ := send(t, h, http.MethodPost, "/api/v1/drawings:batchUpdate", unknown); code != http.StatusNotFound {
		t.Errorf("unknown layout = %d, want 404", code)
	}
}

func TestDrawingsTakeEachToolWithItsAnchors(t *testing.T) {
	store := newStore(t)
	h := handler(store, store, nil)
	lay := firstLayout(t, h)
	anchor := `{"t":1767225600000,"p":100}`
	made := 0
	for tool, n := range map[string]int{"parallel_channel": 3, "fib_extension": 3, "position": 3, "price_range": 2, "date_range": 2} {
		for _, k := range []int{n, n - 1} {
			upsert := strings.Replace(trendLine(0), `"trend_line"`, `"`+tool+`"`, 1)
			made++
			upsert = strings.Replace(upsert, lineID, fmt.Sprintf("019b4a6e-0000-7000-8000-%012d", made), 1)
			upsert = strings.Replace(upsert, `[{"t":1767225600000,"p":100},{"t":1767229200000,"p":105.5}]`, "["+strings.Repeat(anchor+",", k-1)+anchor+"]", 1)
			want := http.StatusOK
			if k != n {
				want = http.StatusUnprocessableEntity
			}
			if code, _ := send(t, h, http.MethodPost, "/api/v1/drawings:batchUpdate", `{"layout":"`+lay+`","instrument":"binance:BTCUSDT","upserts":[`+upsert+`]}`); code != want {
				t.Errorf("%s with %d anchors = %d, want %d", tool, k, code, want)
			}
		}
	}
}

func TestDrawingsOfASourceNoLongerConfiguredStillListAndDelete(t *testing.T) {
	store := newStore(t)
	h := handler(store, store, nil)
	lay := firstLayout(t, h)
	create := `{"layout":"` + lay + `","instrument":"gone:XYZ","upserts":[` + trendLine(0) + `]}`
	if code, b := send(t, h, http.MethodPost, "/api/v1/drawings:batchUpdate", create); code != http.StatusOK {
		t.Fatalf("create = %d %+v", code, b)
	}
	if _, b := send(t, h, http.MethodGet, "/api/v1/drawings?layout="+lay+"&instrument=gone:XYZ", ""); len(b.Items) != 1 {
		t.Fatalf("list = %+v, want the drawing", b.Items)
	}
	code, b := send(t, h, http.MethodPost, "/api/v1/drawings:batchUpdate", `{"layout":"`+lay+`","instrument":"gone:XYZ","deletes":[{"id":"`+lineID+`","version":1}]}`)
	if code != http.StatusOK || len(b.Items) != 0 {
		t.Errorf("delete = %d %+v, want 200 and none left", code, b.Items)
	}
}
