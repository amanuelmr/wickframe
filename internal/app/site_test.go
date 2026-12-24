// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/api/httpapi"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
)

var loopbackAddr = &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 7317}

func TestSiteNames(t *testing.T) {
	for _, tt := range []struct {
		name      string
		publicURL string
		want      site
	}{
		{"public URL", "https://charts.example.com/app", site{
			hosts: []string{"charts.example.com"}, origins: []string{"https://charts.example.com"},
		}},
		{"public URL with a port", "http://10.0.0.5:8080", site{
			hosts: []string{"10.0.0.5:8080"}, origins: []string{"http://10.0.0.5:8080"},
		}},
		{"public URL with case and a default port", "HTTPS://Charts.Example.COM:443/", site{
			hosts: []string{"charts.example.com"}, origins: []string{"https://charts.example.com"},
		}},
		{"loopback", "", site{
			hosts: []string{"127.0.0.1:7317", "localhost:7317", "[::1]:7317"},
			origins: []string{
				"http://127.0.0.1:7317", "http://localhost:7317", "http://[::1]:7317",
				"http://127.0.0.1:5173", "http://localhost:5173", "http://[::1]:5173",
			},
		}},
	} {
		got, err := newSite(tt.publicURL, loopbackAddr)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if diff := cmp.Diff(tt.want, got, cmp.AllowUnexported(site{})); diff != "" {
			t.Errorf("%s (-want +got):\n%s", tt.name, diff)
		}
	}
	for _, bad := range []string{"charts.example.com", "ftp://charts.example.com", "https://"} {
		if _, err := newSite(bad, loopbackAddr); err == nil {
			t.Errorf("newSite(%q) succeeded, want an error", bad)
		}
	}
}

// countingSource counts the history requests it gets.
type countingSource struct {
	marketdata.Connector
	calls *atomic.Int32
}

func (countingSource) Info() marketdata.ConnectorInfo { return marketdata.ConnectorInfo{} }

func (c countingSource) History(context.Context, marketdata.HistoryRequest) ([]marketdata.Candle, error) {
	c.calls.Add(1)
	return nil, nil
}

func TestARebindingRequestIsRefusedBeforeTheSourceIsAsked(t *testing.T) {
	store := openStore(t, t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	y := marketdata.Instrument{
		Source: "src", Symbol: "Y", Display: "Y/USD", Kind: marketdata.KindCryptoSpot, Base: "Y", Quote: "USD",
		TickSize: 0.01, LotSize: 1, Session: "24x7", Timezone: "UTC", Status: marketdata.StatusActive,
	}
	if err := store.UpsertInstruments(t.Context(), []marketdata.Instrument{y}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	history := marketdata.NewHistory(store, store, clock.System{}, marketdata.ConnectorMap{"src": countingSource{calls: &calls}})
	mux := http.NewServeMux()
	httpapi.New(mux, httpapi.Services{Instruments: store, History: history, Log: slog.New(slog.DiscardHandler)})
	upgraded := false
	mux.HandleFunc("GET /api/v1/ws", func(http.ResponseWriter, *http.Request) { upgraded = true })
	names, err := newSite("", loopbackAddr)
	if err != nil {
		t.Fatal(err)
	}
	h := names.check(mux)
	get := func(host, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for _, path := range []string{"/api/v1/candles?instrument=src:Y&tf=1m", "/api/v1/ws", "/"} {
		rec := get("evil.example:7317", path)
		if rec.Code != http.StatusMisdirectedRequest || rec.Header().Get("Content-Type") != "application/problem+json" ||
			!strings.Contains(rec.Body.String(), `"type":"urn:wickframe:problem:misdirected-request"`) {
			t.Errorf("GET %s with a rebound Host = %d %s %s, want a 421 problem", path, rec.Code, rec.Header().Get("Content-Type"), rec.Body)
		}
	}
	if calls.Load() != 0 || upgraded {
		t.Fatalf("a refused request reached the source %d times, the WebSocket handler: %v", calls.Load(), upgraded)
	}

	for _, host := range []string{"127.0.0.1:7317", "LOCALHOST:7317", "[::1]:7317"} {
		if rec := get(host, "/api/v1/candles?instrument=src:Y&tf=1m"); rec.Code != http.StatusOK {
			t.Errorf("GET with Host %s = %d %s, want 200", host, rec.Code, rec.Body)
		}
	}
	if calls.Load() == 0 {
		t.Error("an allowed request never asked the source, so the refusal above proves nothing")
	}
	for _, host := range []string{"127.0.0.1:5173", "127.0.0.1:80", "127.0.0.1"} {
		if rec := get(host, "/"); rec.Code != http.StatusMisdirectedRequest {
			t.Errorf("GET with Host %s = %d, want 421", host, rec.Code)
		}
	}
}

func TestLoopbackAcceptsOnlyLoopbackAddresses(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	for _, c := range []struct {
		addr net.Addr
		ok   bool
	}{
		{&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 7317}, true},
		{&net.TCPAddr{IP: net.IPv6loopback, Port: 7317}, true},
		{ln.Addr(), true},
		{&net.TCPAddr{IP: net.IPv4zero, Port: 7317}, false},
		{&net.TCPAddr{IP: net.IPv6unspecified, Port: 7317}, false},
		{&net.TCPAddr{IP: net.IPv4(192, 168, 1, 20), Port: 7317}, false},
	} {
		if err := loopback("server.listen", c.addr); (err == nil) != c.ok {
			t.Errorf("loopback(%s) = %v, want accepted: %v", c.addr, err, c.ok)
		}
	}
}

func TestRunRefusesANonLoopbackAddressEvenWithAPublicURL(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	dataDir := t.TempDir()
	// A server that starts instead of refusing fails here rather than hanging.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err = Run(ctx, ln, options(t, dataDir, map[string]any{"server.publicURL": "https://charts.example.com"}), slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "which is not loopback") {
		t.Fatalf("Run = %v, want a refusal to listen off loopback", err)
	}
	if entries, _ := os.ReadDir(dataDir); len(entries) != 0 {
		t.Errorf("Run created %d files before refusing to start, want none", len(entries))
	}
}

func TestRunInServerModeRefusesToStartWithoutASecretKey(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err = Run(ctx, ln, options(t, t.TempDir(), map[string]any{"mode": "server"}), slog.New(slog.DiscardHandler))
	if !errors.Is(err, secret.ErrNoKey) {
		t.Fatalf("Run in server mode without a key = %v, want ErrNoKey", err)
	}
}

func TestAnUnspecifiedListenAddressAnswersTheLoopbackNamesOnItsPort(t *testing.T) {
	names, err := newSite("", &net.TCPAddr{IP: net.IPv4zero, Port: 7317})
	if err != nil {
		t.Fatal(err)
	}
	h := names.check(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for host, want := range map[string]int{
		"127.0.0.1:7317": http.StatusNoContent, "localhost:7317": http.StatusNoContent, "[::1]:7317": http.StatusNoContent,
		"0.0.0.0:7317": http.StatusMisdirectedRequest, "192.168.1.20:7317": http.StatusMisdirectedRequest,
		"127.0.0.1:8080": http.StatusMisdirectedRequest, "evil.example:7317": http.StatusMisdirectedRequest,
	} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.Host = host
		h.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Errorf("Host %s = %d, want %d", host, rec.Code, want)
		}
	}
}

func TestRunWithAllowRemoteListensOffLoopbackAndWarns(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	var logs syncBuffer
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, ln, options(t, t.TempDir(), map[string]any{"server.allowRemote": true}), slog.New(slog.NewTextHandler(&logs, nil)))
	}()
	waitReady(t, "127.0.0.1:"+strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run = %v, want nil", err)
	}
	if !strings.Contains(logs.String(), "level=WARN msg=\"server.allowRemote is on: Wickframe has no sign-in yet") {
		t.Errorf("missing the allowRemote warning, logs:\n%s", logs.String())
	}
}

// syncBuffer is a bytes.Buffer that goroutines may log to at once.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p) //nolint:wrapcheck // a strings.Builder never fails
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
