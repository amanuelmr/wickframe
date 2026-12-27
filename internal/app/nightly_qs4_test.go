// SPDX-License-Identifier: AGPL-3.0-only

//go:build nightly

package app

import (
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// QS4 and NFR-REL-01: the real binary is killed with SIGKILL while alerts
// are firing and deliveries are in flight. After a restart every alert has
// fired once, every pending delivery arrives, and saved work is intact. The
// database is SQLite unless WICKFRAME_DATABASE_* in the environment say
// otherwise.
func TestKilledMidFiringTheServerRestartsWithoutDuplicatesAndDeliversThePending_QS4(t *testing.T) {
	const alerts = 20
	bin := filepath.Join(t.TempDir(), "wickframe")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../cmd/wickframe").CombinedOutput(); err != nil { //nolint:gosec // G204: the test's own build
		t.Fatalf("go build: %v\n%s", err, out)
	}

	var (
		mu       sync.Mutex
		ids      = map[string]int{} // webhook-id → deliveries
		answered int
		hold     = true // before the kill, answer three and then hang
	)
	receiver := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		if hold && answered >= 3 {
			answered++
			mu.Unlock()
			<-r.Context().Done()
			return
		}
		answered++
		ids[r.Header.Get("webhook-id")]++
		mu.Unlock()
	}))
	defer receiver.Close()

	free, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	_ = free.Close()
	waitFor := func(what string, d time.Duration, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(d); !ok(); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s did not happen within %v", what, d)
			}
		}
	}
	dataDir := t.TempDir()
	start := func() *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), bin, "serve", "--addr", addr, "--data-dir", dataDir, "--sources", "fake") //nolint:gosec // G204: the binary just built
		cmd.Env = append(os.Environ(), "WICKFRAME_NOTIFY_ALLOW_PRIVATE_HOSTS=127.0.0.1/32")
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		waitFor("the server ready", 30*time.Second, func() bool {
			res, err := http.Get("http://" + addr + "/readyz") //nolint:noctx // a probe
			if err == nil {
				_ = res.Body.Close()
			}
			return err == nil && res.StatusCode == http.StatusOK
		})
		return cmd
	}
	call := func(method, path, body string, out any) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), method, "http://"+addr+path, strings.NewReader(body))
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

	cmd := start()
	var created struct {
		ID string `json:"id"`
	}
	if code := call(http.MethodPost, "/api/v1/layouts", `{"id":"01900000-0000-7000-8000-000000000001","name":"kept","doc":{"panes":[{"instrument":"fake:DEMO","tf":"1m","type":"line","volume":false,"indicators":[],"range":{"from":1767225600000,"to":1767312000000}}]}}`, &created); code != http.StatusCreated {
		t.Fatalf("POST /api/v1/layouts = %d", code)
	}
	if code := call(http.MethodPost, "/api/v1/notification-channels",
		`{"kind":"webhook","name":"hook","settings":{"url":"`+receiver.URL+`/hook","allowHTTP":"true"}}`, &created); code != http.StatusCreated {
		t.Fatalf("POST /api/v1/notification-channels = %d", code)
	}
	channel := created.ID
	alertIDs := make([]string, 0, alerts)
	for i := range alerts {
		if code := call(http.MethodPost, "/api/v1/alerts", `{"name":"over 1 #`+strconv.Itoa(i)+`","instrument":"fake:DEMO","tf":"1m","policy":"once",
			"condition":{"op":"greater_than","a":{"kind":"price"},"b":{"kind":"value","value":1}},"channels":["`+channel+`"]}`, &created); code != http.StatusCreated {
			t.Fatalf("POST /api/v1/alerts = %d", code)
		}
		alertIDs = append(alertIDs, created.ID)
	}
	waitFor("a delivery hanging", 60*time.Second, func() bool { mu.Lock(); defer mu.Unlock(); return answered > 3 })
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	mu.Lock()
	hold = false
	mu.Unlock()

	cmd = start()
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	// A delivery claimed before the kill waits out its 2-minute lease.
	waitFor("every alert's delivery", 4*time.Minute, func() bool { mu.Lock(); defer mu.Unlock(); return len(ids) >= alerts })
	time.Sleep(3 * time.Second) // for any duplicate firing to show

	mu.Lock()
	if len(ids) != alerts {
		t.Errorf("the receiver got %d webhook-ids, want one for each of the %d alerts", len(ids), alerts)
	}
	mu.Unlock()
	for _, id := range alertIDs {
		var events struct {
			Items []struct {
				BarT int64 `json:"barT"`
			} `json:"items"`
		}
		if code := call(http.MethodGet, "/api/v1/alerts/"+id+"/events", "", &events); code != http.StatusOK || len(events.Items) != 1 {
			t.Errorf("alert %s: GET events = %d with %d events, want exactly one", id, code, len(events.Items))
		}
	}
	var layouts struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	if call(http.MethodGet, "/api/v1/layouts", "", &layouts); len(layouts.Items) != 1 || layouts.Items[0].Name != "kept" {
		t.Errorf("layouts after the kill = %+v, want the one saved before it (NFR-REL-01)", layouts.Items)
	}
}
