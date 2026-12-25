// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"encoding/json/v2"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/notify/webhooksig"
)

// An alert notifies its webhook, signed, retrying with the same webhook-id
// when the receiver asks, and the delivery is listed with its attempts; the
// channel's secret is never returned after it was made, nor logged.
func TestAFiringIsDeliveredToItsWebhookSigned(t *testing.T) {
	var mu sync.Mutex
	var hooks []*http.Request
	var bodies [][]byte
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		hooks, bodies = append(hooks, r), append(bodies, b)
		if len(hooks) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer receiver.Close()

	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	// The receiver is on loopback, which channels reach only when allowed.
	opts := options(t, t.TempDir(), map[string]any{"notify.allowPrivateHosts": []string{"127.0.0.1/32"}})
	var logs syncBuffer
	go func() { done <- Run(ctx, ln, opts, slog.New(slog.NewTextHandler(&logs, nil))) }()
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
		req, _ := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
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

	var ch struct {
		ID            string   `json:"id"`
		SigningSecret string   `json:"signingSecret"`
		Secrets       []string `json:"secrets"`
	}
	if code := call(http.MethodPost, "/api/v1/notification-channels",
		`{"kind":"webhook","name":"hook","settings":{"url":"`+receiver.URL+`/hook","allowHTTP":"true"}}`, &ch); code != http.StatusCreated || ch.SigningSecret == "" {
		t.Fatalf("POST /api/v1/notification-channels = %d, signing secret %q", code, ch.SigningSecret)
	}
	var a struct {
		ID string `json:"id"`
	}
	if code := call(http.MethodPost, "/api/v1/alerts", `{"name":"over 1","instrument":"fake:DEMO","tf":"1m","policy":"once",
		"condition":{"op":"greater_than","a":{"kind":"price"},"b":{"kind":"value","value":1}},"channels":["`+ch.ID+`"]}`, &a); code != http.StatusCreated {
		t.Fatalf("POST /api/v1/alerts = %d", code)
	}
	// The fake market ticks once a second; the dispatcher polls once a second.
	for deadline := time.Now().Add(25 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		mu.Lock()
		n := len(hooks)
		mu.Unlock()
		if n >= 2 {
			break
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hooks) != 2 {
		t.Fatalf("the receiver got %d requests, want a refused one and its retry", len(hooks))
	}
	key, _ := webhooksig.DecodeSecret(ch.SigningSecret)
	for i, r := range hooks {
		h := r.Header
		if err := webhooksig.Verify(key, h.Get("webhook-id"), h.Get("webhook-timestamp"), h.Get("webhook-signature"), bodies[i], time.Now(), webhooksig.DefaultTolerance); err != nil {
			t.Errorf("request %d signature: %v", i, err)
		}
	}
	if a, b := hooks[0].Header.Get("webhook-id"), hooks[1].Header.Get("webhook-id"); a == "" || a != b {
		t.Errorf("webhook-id %q then %q, want the same idempotency key on the retry", a, b)
	}
	var ev struct {
		Type  string `json:"type"`
		Alert struct {
			ID string `json:"id"`
		} `json:"alert"`
	}
	if err := json.Unmarshal(bodies[0], &ev); err != nil || ev.Type != "alert.fired" || ev.Alert.ID != a.ID {
		t.Errorf("body %s, %v", bodies[0], err)
	}

	var got struct {
		SigningSecret string   `json:"signingSecret"`
		Secrets       []string `json:"secrets"`
	}
	call(http.MethodGet, "/api/v1/notification-channels/"+ch.ID, "", &got)
	if got.SigningSecret != "" || len(got.Secrets) != 1 || got.Secrets[0] != "signingSecret" {
		t.Errorf("GET channel: signing secret %q, secrets %v; want only the secret's name", got.SigningSecret, got.Secrets)
	}
	var page struct {
		Items []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"items"`
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		call(http.MethodGet, "/api/v1/notification-deliveries", "", &page)
		if len(page.Items) == 1 && page.Items[0].Status == "delivered" {
			break
		}
	}
	if len(page.Items) != 1 || page.Items[0].Status != "delivered" {
		t.Fatalf("deliveries = %+v, want the one, delivered", page.Items)
	}
	var d struct {
		History []struct {
			Result     string `json:"result"`
			HTTPStatus int    `json:"httpStatus"`
		} `json:"history"`
	}
	call(http.MethodGet, "/api/v1/notification-deliveries/"+page.Items[0].ID, "", &d)
	if len(d.History) != 2 || d.History[0].Result != "retry" || d.History[0].HTTPStatus != 503 || d.History[1].Result != "ok" || d.History[1].HTTPStatus != 200 {
		t.Errorf("attempts = %+v, want a retry on 503, then ok with 200", d.History)
	}
	if l := logs.String(); !strings.Contains(l, "deliver a notification") || strings.Contains(l, strings.TrimPrefix(ch.SigningSecret, "whsec_")) {
		t.Errorf("logs hold no failed attempt, or the signing secret:\n%s", l)
	}
}
