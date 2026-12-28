// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"
)

// upload posts a file of candles to import as a same-origin page would.
func (c *client) upload(file, instrument, tf string) (int, string) {
	c.t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for k, v := range map[string]string{"instrument": instrument, "tf": tf, "layout": "wickframe"} {
		_ = w.WriteField(k, v)
	}
	f, _ := w.CreateFormFile("file", "bars.csv")
	_, _ = io.WriteString(f, file)
	_ = w.Close()
	req, err := http.NewRequestWithContext(c.t.Context(), http.MethodPost, c.base+"/api/v1/candle-imports", &body)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Origin", c.base)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(c.cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestAnAdminUploadsChecksAndImportsAFileOfCandles(t *testing.T) {
	s := startServer(t, map[string]any{"server.maxImportMB": "1"})
	admin := s.setUp(t)
	addAnn(admin)
	ann := s.signIn(t, "ann", "ann password")
	file := "time,open,high,low,close,volume\n" +
		"2025-06-02T00:00:00Z,1.1,1.2,1.0,1.15,100\n" +
		"2025-06-02T01:00:00Z,1.15,1.1,1.0,1.12,100\n" + // high below the open
		"2025-06-02T03:00:00Z,1.12,1.3,1.1,1.25,100\n"

	if code, body := ann.upload(file, "csv:EURUSD", "1h"); code != http.StatusForbidden {
		t.Errorf("a member's upload = %d %s, want 403", code, body)
	}
	if code, _ := admin.upload(strings.Repeat("x", 2<<20), "csv:EURUSD", "1h"); code != http.StatusRequestEntityTooLarge {
		t.Errorf("a 2 MiB upload over a 1 MiB limit = %d, want 413", code)
	}
	code, body := admin.upload(file, "csv:EURUSD", "1h")
	var imp struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Report struct {
			Rows int `json:"rows"`
			Bad  []struct {
				Line int `json:"line"`
			} `json:"bad"`
			First []struct {
				T int64 `json:"t"`
			} `json:"first"`
		} `json:"report"`
	}
	if code != http.StatusCreated || json.Unmarshal([]byte(body), &imp) != nil {
		t.Fatalf("upload = %d %s, want 201", code, body)
	}
	if imp.Status != "checked" || imp.Report.Rows != 2 || len(imp.Report.Bad) != 1 || imp.Report.Bad[0].Line != 3 || len(imp.Report.First) != 2 {
		t.Fatalf("check %+v, want two good bars and line 3 bad", imp)
	}
	if code, _ := ann.do(http.MethodGet, "/api/v1/candle-imports/"+imp.ID, nil); code != http.StatusForbidden {
		t.Errorf("a member reading the import = %d, want 403", code)
	}
	admin.must(http.StatusUnprocessableEntity, http.MethodPost, "/api/v1/candle-imports/"+imp.ID+":start", map[string]bool{}, nil)
	admin.must(http.StatusAccepted, http.MethodPost, "/api/v1/candle-imports/"+imp.ID+":start", map[string]bool{"skipBad": true}, nil)
	for deadline := time.Now().Add(5 * time.Second); imp.Status != "done"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("import still %s", imp.Status)
		}
		admin.must(http.StatusOK, http.MethodGet, "/api/v1/candle-imports/"+imp.ID, nil, &imp)
	}
	var page struct {
		Bars []struct {
			T int64 `json:"t"`
		} `json:"bars"`
		Gaps []any `json:"gaps"`
	}
	ann.must(http.StatusOK, http.MethodGet, "/api/v1/candles?instrument=csv:EURUSD&tf=1h&from=1748822400000&to=1748836800000", nil, &page)
	if len(page.Bars) != 2 || page.Bars[0].T != 1_748_822_400_000 || page.Bars[1].T != 1_748_833_200_000 {
		t.Errorf("bars %+v, want the two imported bars and nothing made up between them", page.Bars)
	}
	var audit struct {
		Items []struct {
			Action string `json:"action"`
			Target string `json:"target"`
		} `json:"items"`
	}
	admin.must(http.StatusOK, http.MethodGet, "/api/v1/audit", nil, &audit)
	if len(audit.Items) == 0 || audit.Items[0].Action != "candle_import" || audit.Items[0].Target != "instrument:csv:EURUSD" {
		t.Errorf("newest audit entry %+v, want the import", audit.Items)
	}
}

// importFile uploads a Wickframe CSV as admin and imports it.
func (c *client) importFile(file, instrument, tf string) {
	c.t.Helper()
	code, body := c.upload(file, instrument, tf)
	var imp struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if code != http.StatusCreated || json.Unmarshal([]byte(body), &imp) != nil {
		c.t.Fatalf("upload = %d %s, want 201", code, body)
	}
	c.must(http.StatusAccepted, http.MethodPost, "/api/v1/candle-imports/"+imp.ID+":start", map[string]bool{}, nil)
	for deadline := time.Now().Add(5 * time.Second); imp.Status != "done"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatalf("import still %s", imp.Status)
		}
		c.must(http.StatusOK, http.MethodGet, "/api/v1/candle-imports/"+imp.ID, nil, &imp)
	}
}

func TestAnExportImportsBackAsTheSameBars_FRDATA15(t *testing.T) {
	s := startServer(t, map[string]any{"server.maxExportBars": "3"})
	admin := s.setUp(t)
	addAnn(admin)
	ann := s.signIn(t, "ann", "ann password")
	admin.importFile("time,open,high,low,close,volume,quote_volume,trades\n"+
		"2025-06-02T00:00:00Z,1.1,1.2,1.0,1.15,100,115.5,7\n"+
		"2025-06-02T01:00:00Z,1.15,1.17,1.1,1.12,0.5,,\n"+
		"2025-06-02T03:00:00Z,1.12,1.3,1.1,1.25,100,,3\n"+
		"2025-06-02T04:00:00Z,1.25,1.3,1.2,1.21,100,,\n", "csv:EURUSD", "1h")

	if code, body := ann.do(http.MethodGet, "/api/v1/candles:export?instrument=csv:EURUSD&tf=1h", nil); code != http.StatusUnprocessableEntity {
		t.Errorf("exporting 4 bars over a limit of 3 = %d %s, want 422", code, body)
	}
	const three = "/api/v1/candles:export?tf=1h&to=1748833200000&instrument="
	code, exported := ann.do(http.MethodGet, three+"csv:EURUSD", nil)
	want := "time,open,high,low,close,volume,quote_volume,trades\n" +
		"2025-06-02T00:00:00Z,1.1,1.2,1,1.15,100,115.5,7\n" +
		"2025-06-02T01:00:00Z,1.15,1.17,1.1,1.12,0.5,,\n" +
		"2025-06-02T03:00:00Z,1.12,1.3,1.1,1.25,100,,3\n"
	if code != http.StatusOK || exported != want {
		t.Fatalf("export = %d\n%s\nwant\n%s", code, exported, want)
	}
	admin.importFile(exported, "csv:COPY", "1h")
	if _, again := ann.do(http.MethodGet, three+"csv:COPY", nil); again != exported {
		t.Errorf("the imported export exports as\n%s\nwant\n%s", again, exported)
	}
	if code, body := ann.do(http.MethodGet, three+"csv:EURUSD&format=parquet", nil); code != http.StatusOK || !strings.HasPrefix(body, "PAR1") {
		t.Errorf("parquet export = %d, starting %.8q, want 200 and a Parquet file", code, body)
	}
}
