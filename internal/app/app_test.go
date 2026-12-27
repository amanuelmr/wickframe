// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/amanuelmr/wickframe/internal/api/ws"
	"github.com/amanuelmr/wickframe/internal/bus"
	"github.com/amanuelmr/wickframe/internal/config"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/store/sqlite"
)

// demoID is fake:DEMO's ID: the first instrument a new store holds.
const demoID = 1

func TestServeStreamsDemoCandlesAndShutsDown(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	const storedT = 1_767_225_600_000 // left by an earlier run
	store := openStore(t, dataDir)
	if err := store.UpsertCandles(t.Context(), []marketdata.Candle{{InstrumentID: demoID, TF: marketdata.TF1m, T: storedT, O: 1, H: 1, L: 1, C: 1}}); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, ln, options(t, dataDir, nil), slog.New(slog.DiscardHandler))
	}()
	addr := ln.Addr().String()
	waitReady(t, addr)
	if code := get(t, "http://"+addr+"/livez"); code != http.StatusOK {
		t.Errorf("GET /livez = %d, want 200", code)
	}
	// A probe names the pod or container, not the server's public host.
	probe, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/readyz", nil)
	probe.Host = "10.1.2.3:7317"
	if res, err := http.DefaultClient.Do(probe); err != nil || res.StatusCode != http.StatusOK {
		t.Errorf("GET /readyz with another Host = %v, %v; want 200", res, err)
	} else {
		_ = res.Body.Close()
	}

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", res.StatusCode)
	}

	c, _, err := websocket.Dial(t.Context(), "ws://"+addr+"/api/v1/ws", &websocket.DialOptions{Subprotocols: []string{ws.Protocol}}) //nolint:bodyclose // closed by the library on success
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.CloseNow() //nolint:errcheck // already closed by the server when the test passes
	msg := `{"type":"subscribe","sub":"c1","channel":"candles","instrument":"fake:DEMO","tf":"1m"}`
	if err := c.Write(t.Context(), websocket.MessageText, []byte(msg)); err != nil {
		t.Fatalf("write: %v", err)
	}
	for _, want := range []string{"subscribed", "candle"} {
		var got struct {
			Type        string `json:"type"`
			Sub         string `json:"sub"`
			Seq         int64  `json:"seq"`
			State       string `json:"state"`
			LastClosedT int64  `json:"lastClosedT"`
		}
		var data []byte
		// The stream's status comes with its first update, before or after it.
		for got.Type == "" || got.Type == "status" {
			_, data, err = c.Read(t.Context())
			if err != nil {
				t.Fatalf("read %s: %v", want, err)
			}
			got.Type = ""
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatalf("got %s: %v", data, err)
			}
		}
		if got.Type != want || got.Sub != "c1" {
			t.Fatalf("got %s, want a %s message for c1", data, want)
		}
		// The bar before the forming one, not the older one stored.
		if forming := time.Now().Truncate(time.Minute).UnixMilli(); want == "subscribed" && (got.LastClosedT < forming-2*60_000 || got.LastClosedT >= forming) {
			t.Fatalf("got %s, want lastClosedT the minute before %d", data, forming)
		}
		if want == "candle" && (got.Seq != 1 || got.State != "forming") {
			t.Fatalf("got %s, want the first forming update", data)
		}
	}

	history := fmt.Sprintf("http://%s/api/v1/candles?instrument=fake:DEMO&tf=1m&to=%d", addr, int64(storedT))
	req, _ = http.NewRequestWithContext(t.Context(), http.MethodGet, history, nil)
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET history: %v", err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if want := `{"bars":[{"t":1767225600000,"o":1,"h":1,"l":1,"c":1,"v":0,"rev":0}],"historyComplete":true}`; res.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != want {
		t.Fatalf("GET history = %d %s, want %s", res.StatusCode, body, want)
	}

	req, _ = http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/api/v1/instruments?query=dem", nil)
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET instruments: %v", err)
	}
	body, _ = io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), `"key":"fake:DEMO"`) || !strings.Contains(string(body), `"status":"active"`) {
		t.Fatalf("GET instruments = %d %s, want the synced fake:DEMO", res.StatusCode, body)
	}

	get(t, "http://"+addr+"/api/v1/instruments/fake:DEMO")
	req, _ = http.NewRequestWithContext(t.Context(), "PURGE", "http://"+addr+"/nowhere", nil)
	if res, err := http.DefaultClient.Do(req); err == nil {
		_ = res.Body.Close()
	}
	req, _ = http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/metrics", nil)
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	body, _ = io.ReadAll(res.Body)
	_ = res.Body.Close()
	metrics := string(body)
	for _, want := range []string{
		`wickframe_build_info{commit="`,
		"go_goroutines ",
		`wickframe_http_requests_total{code="200",method="GET",route="GET /api/v1/candles"} 1`,
		`wickframe_http_requests_total{code="200",method="GET",route="GET /api/v1/instruments/{key}"} 1`,
		`wickframe_http_requests_total{code="200",method="GET",route="GET /readyz"}`,
		`wickframe_http_requests_total{code="405",method="other",route="unmatched"} 1`,
		`wickframe_http_request_duration_seconds_count{method="GET",route="GET /api/v1/candles"} 1`,
		"wickframe_ws_clients 1",
		"wickframe_ws_subscriptions 1",
		`wickframe_source_state{source="fake",state="connected"} 1`,
		`wickframe_source_state{source="fake",state="error"} 0`,
		`wickframe_catalogue_sync_duration_seconds_count{source="fake"} 1`,
		"wickframe_outbox_pending 0",
		"wickframe_outbox_dead_letters 0",
		"wickframe_db_errors_total 0",
	} {
		if !strings.Contains(metrics, want) {
			t.Errorf("GET /metrics lacks %s:\n%s", want, metrics)
		}
	}
	for _, leak := range []string{"DEMO", "nowhere"} {
		if strings.Contains(metrics, leak) {
			t.Errorf("GET /metrics has %q in a label:\n%s", leak, metrics)
		}
	}

	// http.Server.Shutdown waits up to 5 s for a connection that has sent no
	// request yet, which the client's pool may hold.
	http.DefaultClient.CloseIdleConnections()
	cancel()
	// Messages sent before the close, such as the stream's status, are read past.
	readCtx, stopReading := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopReading()
	for err = nil; err == nil; {
		_, _, err = c.Read(readCtx)
	}
	if websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Errorf("connection ended with %v, want close code 1001", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return within 5 s of cancellation")
	}
}

// openStore opens and migrates the database in dataDir like Run does.
func openStore(t *testing.T, dataDir string) *sqlite.Store {
	t.Helper()
	store, err := sqlite.Open(t.Context(), filepath.Join(dataDir, "wickframe.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(t.Context()); err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	return store
}

func TestRunRefusesAnUnknownSource(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	err = Run(t.Context(), ln, options(t, t.TempDir(), map[string]any{"sources": []string{"fake", "nyse"}}), slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), `unknown source "nyse"`) {
		t.Errorf("Run = %v, want an unknown source error", err)
	}
}

func TestPublisherDropsInvalidUpdatesWithAWarning(t *testing.T) {
	hub := bus.New[marketdata.CandleUpdate]()
	s := hub.Subscribe(marketdata.CandleTopic(demoID, marketdata.TF1m))
	defer s.Close()
	closed := hub.SubscribeLossless(marketdata.ClosedTopic)
	defer closed.Close()
	var logs bytes.Buffer
	p := publisher{hub: hub, log: slog.New(slog.NewTextHandler(&logs, nil))}
	sub := marketdata.StreamSub{Symbol: "DEMO", TF: marketdata.TF1m}

	p.Candle(marketdata.CandleUpdate{InstrumentID: demoID, Sub: sub, T: 0, O: 1, H: 2, L: 1, C: 2, Closed: true})
	p.Candle(marketdata.CandleUpdate{InstrumentID: demoID, Sub: sub, T: 60_000, O: 2, H: 1, L: 1, C: 2}) // high below open
	p.Candle(marketdata.CandleUpdate{InstrumentID: demoID, Sub: sub, T: 60_000, O: 2, H: 3, L: 2, C: 3})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var got []int64
	for {
		u, err := s.Next(ctx)
		if err != nil {
			break
		}
		got = append(got, u.T)
	}
	if want := []int64{0, 60_000}; !slices.Equal(got, want) {
		t.Errorf("published bar times %v, want %v", got, want)
	}
	u, err := closed.Next(ctx)
	if err != nil || u.T != 0 || u.InstrumentID != demoID {
		t.Errorf("closed topic got %+v, %v; want bar 0 of instrument %d", u, err, demoID)
	}
	if u, err := closed.Next(ctx); err == nil {
		t.Errorf("closed topic got a second update %+v, want only the closed bar", u)
	}
	if !strings.Contains(logs.String(), "level=WARN msg=\"dropped an invalid candle update\" err=\"high and low do not contain open and close\"") {
		t.Errorf("missing the warning for the invalid update, logs:\n%s", logs.String())
	}
}

// options returns the default options with the data directory dir and the
// keys set, by key name.
func options(t *testing.T, dir string, set map[string]any) Options {
	t.Helper()
	all := map[string]any{"dataDir": dir, "sources": []string{"fake"}} // no test reaches the network
	maps.Copy(all, set)
	c, _, err := config.Load("", nil, all)
	if err != nil {
		t.Fatal(err)
	}
	return Options{Config: c}
}

// refusal runs the server with opts on loopback and returns why it would not
// start, failing if it started.
func refusal(t *testing.T, opts Options) error {
	t.Helper()
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err = Run(ctx, ln, opts, slog.New(slog.DiscardHandler))
	if err == nil {
		t.Fatal("Run started")
	}
	return err
}

func TestRunRefusesASchemaItDoesNotMatch(t *testing.T) {
	behind := refusal(t, options(t, t.TempDir(), map[string]any{"database.migrate": false}))
	if !strings.Contains(behind.Error(), "is at migration 0 and this binary needs") {
		t.Errorf("Run with migrations off on an empty database = %v, want a refusal naming database.migrate", behind)
	}

	path := filepath.Join(t.TempDir(), "elsewhere.db")
	s, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "INSERT INTO goose_db_version (version_id, is_applied) VALUES (9999, true)"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	ahead := refusal(t, options(t, t.TempDir(), map[string]any{"database.sqlite.path": path}))
	if !strings.Contains(ahead.Error(), "is at migration 9999, newer than this binary's") {
		t.Errorf("Run on a database a newer binary migrated = %v, want a refusal", ahead)
	}
}

// get returns the status of a GET of url.
func get(t *testing.T, url string) int {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	return res.StatusCode
}

// waitReady waits up to 10 s for the server at addr to be ready.
func waitReady(t *testing.T, addr string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if get(t, "http://"+addr+"/readyz") == http.StatusOK {
			return
		}
	}
	t.Fatal("the server was not ready within 10 s")
}

func TestMetricsAreServedOnlyOnTheAdminListenerWhenOneIsSet(t *testing.T) {
	free, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	admin := free.Addr().String()
	_ = free.Close()
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, ln, options(t, t.TempDir(), map[string]any{"server.admin.listen": admin}), slog.New(slog.DiscardHandler))
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run = %v", err)
		}
	}()
	waitReady(t, ln.Addr().String())

	body := func(url string) string {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", url, err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	if got := body("http://" + admin + "/metrics"); !strings.Contains(got, "wickframe_build_info") {
		t.Errorf("the admin listener's /metrics = %.200s, want the metrics", got)
	}
	if got := body("http://" + ln.Addr().String() + "/metrics"); strings.Contains(got, "wickframe_build_info") {
		t.Error("the main listener serves /metrics with an admin listener set")
	}
	http.DefaultClient.CloseIdleConnections()
}

func TestTheComponentsStopAfterARequestOutlastsTheDrain(t *testing.T) {
	drainTimeout = 100 * time.Millisecond
	t.Cleanup(func() { drainTimeout = 25 * time.Second })
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, ln, options(t, t.TempDir(), nil), slog.New(slog.DiscardHandler)) }()
	waitReady(t, ln.Addr().String())
	http.DefaultClient.CloseIdleConnections()

	// Half a request keeps its connection active until ReadHeaderTimeout.
	conn, err := new(net.Dialer).DialContext(t.Context(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // for the server to read it
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want nil: the components, the persister among them, stopped in their own time", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return within 10 s")
	}
}

func TestARequestInFlightAtShutdownCompletesAndRunReturnsWithin30s_NFRREL04(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, ln, options(t, t.TempDir(), map[string]any{"server.shutdownDelay": "0s"}), slog.New(slog.DiscardHandler))
	}()
	waitReady(t, ln.Addr().String())
	http.DefaultClient.CloseIdleConnections()

	conn, err := new(net.Dialer).DialContext(t.Context(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	body := `{"id":"01900000-0000-7000-8000-000000000001","name":"in flight","doc":{"panes":[{"instrument":"fake:DEMO","tf":"1m","type":"line","volume":false,"indicators":[],"range":{"from":1767225600000,"to":1767312000000}}]}}`
	if _, err := fmt.Fprintf(conn, "POST /api/v1/layouts HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", ln.Addr(), len(body), body[:5]); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // for the handler to start reading the body
	start := time.Now()
	cancel()
	time.Sleep(50 * time.Millisecond)
	if _, err := conn.Write([]byte(body[5:])); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("the request in flight got no response: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Errorf("the request in flight got %d, want 201", resp.StatusCode)
	}
	select {
	case err := <-done:
		if err != nil || time.Since(start) > 30*time.Second {
			t.Errorf("Run = %v after %v, want nil within 30 s", err, time.Since(start))
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return within 30 s")
	}
}

func TestReadyzAnswers503ForTheShutdownDelayBeforeTheListenerCloses(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, ln, options(t, t.TempDir(), map[string]any{"server.shutdownDelay": "1s"}), slog.New(slog.DiscardHandler))
	}()
	waitReady(t, addr)
	http.DefaultClient.CloseIdleConnections()
	start := time.Now()
	cancel()
	time.Sleep(100 * time.Millisecond)
	// A new connection during the delay is still accepted, and told to go.
	if code := get(t, "http://"+addr+"/readyz"); code != http.StatusServiceUnavailable {
		t.Errorf("GET /readyz during the shutdown delay = %d, want 503", code)
	}
	http.DefaultClient.CloseIdleConnections()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
		if took := time.Since(start); took < time.Second {
			t.Errorf("Run returned %s after shutdown began, want after the 1s delay", took)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return within 10 s")
	}
}
