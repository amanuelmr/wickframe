// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"encoding/json/v2"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTheServerFiresAnAlertOnTheFakeMarketWithNoBrowserOpen_FRALERT09(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, ln, options(t, t.TempDir(), nil), slog.New(slog.DiscardHandler)) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run = %v", err)
		}
	}()
	base := "http://" + ln.Addr().String()
	waitReady(t, ln.Addr().String())
	call := func(method, path, body string, out any) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatalf("%s %s: %v in %s", method, path, err, b)
			}
		}
		return res.StatusCode
	}
	var a struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if code := call(http.MethodPost, "/api/v1/alerts", `{"name":"over 1","instrument":"fake:DEMO","tf":"1m","policy":"once",
		"condition":{"op":"greater_than","a":{"kind":"price"},"b":{"kind":"value","value":1}}}`, &a); code != http.StatusCreated {
		t.Fatalf("POST /api/v1/alerts = %d", code)
	}
	var events struct {
		Items []struct {
			Values struct {
				A *float64 `json:"a"`
			} `json:"values"`
		} `json:"items"`
	}
	// The fake market ticks once a second, around 100.
	for deadline := time.Now().Add(15 * time.Second); len(events.Items) == 0 && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		call(http.MethodGet, "/api/v1/alerts/"+a.ID+"/events", "", &events)
	}
	if len(events.Items) != 1 || events.Items[0].Values.A == nil || *events.Items[0].Values.A <= 1 {
		t.Fatalf("events = %+v, want one firing on a price over 1", events.Items)
	}
	call(http.MethodGet, "/api/v1/alerts/"+a.ID, "", &a)
	if a.Status != "paused" {
		t.Errorf("status after a once alert fired = %q, want paused", a.Status)
	}
}
