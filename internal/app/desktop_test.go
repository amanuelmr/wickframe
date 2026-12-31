// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/desktop"
)

// The desktop app's wiring: personal mode on a random loopback port, whose
// origin is the public URL, behind the gate.
func TestTheDesktopGateAdmitsOnlyItsWindow(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	origin := "http://" + ln.Addr().String()
	gate, handoff := desktop.NewGate(func(string) {}, time.Now)
	opts := options(t, t.TempDir(), map[string]any{"server.publicURL": origin})
	opts.Wrap = gate.Wrap
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, ln, opts, slog.New(slog.DiscardHandler)) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run = %v", err)
		}
	})
	waitReady(t, ln.Addr().String())

	if code := get(t, origin+"/api/v1/layouts"); code != http.StatusForbidden {
		t.Errorf("another local program = %d, want 403", code)
	}
	rebound, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, origin+handoff, nil)
	rebound.Host = "rebind.example.test:" + strings.TrimPrefix(origin, "http://127.0.0.1:")
	res, err := http.DefaultClient.Do(rebound)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("a DNS-rebound page = %d, want 421", res.StatusCode)
	}

	jar, _ := cookiejar.New(nil)
	window := &http.Client{Jar: jar}
	res, err = window.Get(origin + handoff) //nolint:noctx // a test's short request
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Request.URL.Path != "/" || !strings.Contains(string(page), "<title>Wickframe</title>") {
		t.Errorf("the window = %d at %s, want the web UI at /", res.StatusCode, res.Request.URL)
	}
	res, err = window.Get(origin + "/api/v1/layouts") //nolint:noctx // a test's short request
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("the window's API request = %d, want 200", res.StatusCode)
	}
}
