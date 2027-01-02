// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/script/worker"
)

// The test binary is also the script worker the server starts.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == worker.Command {
		mib, _ := strconv.Atoi(os.Args[2])
		worker.Main(mib)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const smaScript = `indicator(title = "My SMA")
length = param("length", 9, min = 1, max = 1000)
plot("sma")

def init():
    return {}

def step(s):
    if len(close) < length:
        return nan
    total = 0.0
    for i in range(length):
        total += close[length - 1 - i]
    return total / length
`

type scriptBody struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	Disabled   string `json:"disabled"`
	Version    int32  `json:"version"`
	Descriptor struct {
		ID     string `json:"id"`
		Params []struct {
			ID string `json:"id"`
		} `json:"params"`
	} `json:"descriptor"`
}

// importBars imports 100 hourly bars as csv:SCRIPTS.
func importBars(c *client) {
	var b strings.Builder
	b.WriteString("time,open,high,low,close,volume,quote_volume,trades\n")
	t0 := time.Date(2025, 6, 2, 0, 0, 0, 0, time.UTC)
	for i := range 100 {
		p := 100 + 10*math.Sin(float64(i)/5)
		fmt.Fprintf(&b, "%s,%g,%g,%g,%g,10,,\n", t0.Add(time.Duration(i)*time.Hour).Format(time.RFC3339), p, p+1, p-1, p+0.5)
	}
	c.importFile(b.String(), "csv:SCRIPTS", "1h")
}

type seriesBody struct {
	Points []struct {
		T      int64               `json:"t"`
		Values map[string]*float64 `json:"values"`
	} `json:"points"`
}

func TestScriptsAreSavedExportedImportedAndPlottedLikeABuiltIn_FRIND07(t *testing.T) {
	c := startServer(t, nil).setUp(t)
	importBars(c)

	code, body := c.do(http.MethodPost, "/api/v1/scripts:validate", map[string]string{"source": "indicator(title = \"t\")\nplot(\"v\")\nx = \n"})
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, `"location":"body.source"`) || !strings.Contains(body, "3:") {
		t.Errorf("validate a broken script = %d %s, want 422 at body.source on line 3", code, body)
	}

	var sc scriptBody
	c.must(http.StatusCreated, http.MethodPost, "/api/v1/scripts", map[string]string{"source": smaScript}, &sc)
	if sc.Version != 1 || sc.Descriptor.ID != "script:"+sc.ID || len(sc.Descriptor.Params) != 1 || c.header.Get("ETag") != `"1"` {
		t.Fatalf("created %+v, ETag %s", sc, c.header.Get("ETag"))
	}

	code, exported := c.do(http.MethodGet, "/api/v1/scripts/"+sc.ID+"/source", nil)
	if code != http.StatusOK || exported != smaScript || c.header.Get("Content-Disposition") != `attachment; filename="My_SMA.star"` {
		t.Fatalf("export = %d %q, %s", code, exported, c.header.Get("Content-Disposition"))
	}
	var imported scriptBody
	c.must(http.StatusCreated, http.MethodPost, "/api/v1/scripts", map[string]string{"source": exported}, &imported)
	if imported.ID == sc.ID || imported.Source != smaScript {
		t.Errorf("imported %+v, want a new script with the same source", imported)
	}

	edited := strings.Replace(smaScript, "My SMA", "My SMA 2", 1)
	if code, _ := c.do(http.MethodPut, "/api/v1/scripts/"+sc.ID, map[string]string{"source": edited}); code != http.StatusPreconditionRequired {
		t.Errorf("PUT without If-Match = %d, want 428", code)
	}
	c.must(http.StatusOK, http.MethodPut, "/api/v1/scripts/"+sc.ID, map[string]string{"source": edited}, &sc, "If-Match", `"1"`)
	if sc.Version != 2 {
		t.Errorf("edited to version %d, want 2", sc.Version)
	}
	if code, _ := c.do(http.MethodPut, "/api/v1/scripts/"+sc.ID, map[string]string{"source": edited}, "If-Match", `"1"`); code != http.StatusPreconditionFailed {
		t.Errorf("PUT at a stale version = %d, want 412", code)
	}

	_, catalogue := c.do(http.MethodGet, "/api/v1/indicators", nil)
	if !strings.Contains(catalogue, `"id":"script:`+sc.ID+`"`) || !strings.Contains(catalogue, `"category":"script"`) {
		t.Errorf("the catalogue lacks the script")
	}

	series := func(id string) seriesBody {
		t.Helper()
		var out seriesBody
		c.must(http.StatusOK, http.MethodGet, "/api/v1/indicators/"+id+"/series?instrument=csv:SCRIPTS&tf=1h&limit=200&params="+url.QueryEscape(`{"length":9}`), nil, &out)
		return out
	}
	want, got := series("sma"), series("script:"+sc.ID)
	if len(got.Points) != 100 || len(got.Points) != len(want.Points) {
		t.Fatalf("the script has %d points, the built-in %d", len(got.Points), len(want.Points))
	}
	for i, p := range got.Points {
		w, g := want.Points[i].Values["sma"], p.Values["sma"]
		if (w == nil) != (g == nil) || w != nil && math.Abs(*w-*g) > 1e-9*math.Max(1, math.Abs(*w)) {
			t.Fatalf("bar %d: the script gives %v, the built-in %v", p.T, g, w)
		}
	}

	c.must(http.StatusNoContent, http.MethodDelete, "/api/v1/scripts/"+sc.ID, nil, nil)
	if code, _ := c.do(http.MethodGet, "/api/v1/indicators/script:"+sc.ID+"/series?instrument=fake:DEMO&tf=1m", nil); code != http.StatusNotFound {
		t.Errorf("the series of a deleted script = %d, want 404", code)
	}
}

// A script past its step budget is disabled with the reason, its values are
// null, and the server goes on serving.
func TestARunawayScriptIsDisabledAndTheServerGoesOn(t *testing.T) {
	c := startServer(t, nil).setUp(t)
	var sc scriptBody
	c.must(http.StatusCreated, http.MethodPost, "/api/v1/scripts", map[string]string{
		"source": "indicator(title = \"loop\")\nplot(\"v\")\ndef init():\n    return {}\ndef step(s):\n    for i in range(1000000000):\n        pass\n    return 0.0\n",
	}, &sc)
	importBars(c)
	var out seriesBody
	c.must(http.StatusOK, http.MethodGet, "/api/v1/indicators/script:"+sc.ID+"/series?instrument=csv:SCRIPTS&tf=1h&limit=20", nil, &out)
	if len(out.Points) != 20 {
		t.Fatalf("%d points, want 20", len(out.Points))
	}
	for _, p := range out.Points {
		if p.Values["v"] != nil {
			t.Fatalf("bar %d has a value, %v", p.T, *p.Values["v"])
		}
	}
	c.must(http.StatusOK, http.MethodGet, "/api/v1/scripts/"+sc.ID, nil, &sc)
	if !strings.Contains(sc.Disabled, "steps") {
		t.Errorf("disabled = %q, want the step budget", sc.Disabled)
	}
	_, catalogue := c.do(http.MethodGet, "/api/v1/indicators", nil)
	var cat struct {
		Indicators []struct {
			ID       string `json:"id"`
			Disabled string `json:"disabled"`
		} `json:"indicators"`
	}
	_ = json.Unmarshal([]byte(catalogue), &cat)
	if last := cat.Indicators[len(cat.Indicators)-1]; last.ID != "script:"+sc.ID || last.Disabled == "" {
		t.Errorf("the catalogue shows %+v, want the script disabled", last)
	}
}
