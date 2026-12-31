// SPDX-License-Identifier: AGPL-3.0-only

package desktop

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fixture struct {
	gate    http.Handler
	handoff string
	now     time.Time
	opened  []string
}

func newFixture() *fixture {
	f := &fixture{now: time.Unix(1_767_225_600, 0)}
	g, path := NewGate(func(u string) { f.opened = append(f.opened, u) }, func() time.Time { return f.now })
	f.handoff = path
	f.gate = g.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("app")) }))
	return f
}

func (f *fixture) do(method, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(context.Background(), method, path, nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	f.gate.ServeHTTP(w, r)
	return w
}

func (f *fixture) signIn(t *testing.T) *http.Cookie {
	t.Helper()
	w := f.do(http.MethodGet, f.handoff)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("handoff = %d to %q, want 303 to /", w.Code, w.Header().Get("Location"))
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == secretCookie {
			if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
				t.Errorf("secret cookie %+v, want HttpOnly and SameSite=Strict", c)
			}
			return c
		}
	}
	t.Fatal("handoff set no secret cookie")
	return nil
}

func TestTheWindowSignsInOnceAndOtherCallersAreRefused(t *testing.T) {
	f := newFixture()
	if w := f.do(http.MethodGet, "/api/v1/layouts"); w.Code != http.StatusForbidden {
		t.Errorf("a request with no cookie = %d, want 403", w.Code)
	}
	c := f.signIn(t)
	if w := f.do(http.MethodGet, "/api/v1/layouts", c); w.Code != http.StatusOK || w.Body.String() != "app" {
		t.Errorf("the window's request = %d %q, want the app's 200", w.Code, w.Body)
	}
	wrong := *c //nolint:gosec // a request cookie, sent rather than set
	wrong.Value = strings.Repeat("0", len(c.Value))
	if w := f.do(http.MethodGet, "/", &wrong); w.Code != http.StatusForbidden {
		t.Errorf("a wrong secret = %d, want 403", w.Code)
	}
	if w := f.do(http.MethodGet, f.handoff); w.Code != http.StatusNotFound {
		t.Errorf("the code a second time = %d, want 404", w.Code)
	}
}

func TestTheHandoffRefusesAnExpiredOrWrongCodeAndOtherMethods(t *testing.T) {
	f := newFixture()
	if w := f.do(http.MethodGet, HandoffPrefix+strings.Repeat("a", 64)); w.Code != http.StatusNotFound {
		t.Errorf("a wrong code = %d, want 404", w.Code)
	}
	if w := f.do(http.MethodPost, f.handoff); w.Code != http.StatusNotFound {
		t.Errorf("POST = %d, want 404", w.Code)
	}
	if w := f.do(http.MethodGet, HandoffPrefix); w.Code != http.StatusNotFound {
		t.Errorf("no code = %d, want 404", w.Code)
	}
	f.now = f.now.Add(HandoffTTL)
	if w := f.do(http.MethodGet, f.handoff); w.Code != http.StatusNotFound || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("an expired code = %d, Cache-Control %q; want 404, no-store", w.Code, w.Header().Get("Cache-Control"))
	}
}

func TestOnlyOneOfManyConcurrentHandoffsWins(t *testing.T) {
	f := newFixture()
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 64 {
		wg.Go(func() {
			if f.do(http.MethodGet, f.handoff).Code == http.StatusSeeOther {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Errorf("%d handoffs won, want 1", wins.Load())
	}
}

func TestOpenPassesOnlyHTTPURLsFromTheWindow(t *testing.T) {
	f := newFixture()
	if w := f.do(http.MethodPost, OpenPath+"?url=https://example.test/terms"); w.Code != http.StatusForbidden {
		t.Errorf("open with no cookie = %d, want 403", w.Code)
	}
	c := f.signIn(t)
	for _, bad := range []string{"file:///etc/passwd", "javascript:alert(1)", "https://", ""} {
		if w := f.do(http.MethodPost, OpenPath+"?url="+bad, c); w.Code != http.StatusBadRequest {
			t.Errorf("open %q = %d, want 400", bad, w.Code)
		}
	}
	if w := f.do(http.MethodGet, OpenPath+"?url=https://example.test/terms", c); w.Code != http.StatusBadRequest {
		t.Errorf("open by GET = %d, want 400", w.Code)
	}
	if w := f.do(http.MethodPost, OpenPath+"?url=https://example.test/terms", c); w.Code != http.StatusNoContent {
		t.Errorf("open = %d, want 204", w.Code)
	}
	if len(f.opened) != 1 || f.opened[0] != "https://example.test/terms" {
		t.Errorf("opened %q, want only the terms URL", f.opened)
	}
}
