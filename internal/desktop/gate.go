// SPDX-License-Identifier: AGPL-3.0-only

// Package desktop admits only the desktop app's own window to the personal-mode
// server it starts on loopback (ADR-0009 rule 2, 11-security T1). Other local
// programs, and pages in the user's browser, reach that port too.
//
// The window opens at HandoffPrefix plus a single-use code that expires after
// HandoffTTL. Spending it sets a per-launch secret as an HttpOnly cookie, which
// every other request must carry.
package desktop

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// HandoffPrefix is the path the window opens at, followed by the code.
	HandoffPrefix = "/desktop/handoff/"
	// HandoffTTL is how long the code is valid.
	HandoffTTL = 30 * time.Second
	// ShellCookie tells the web UI it runs in the desktop app, so external
	// links go to OpenPath.
	ShellCookie = "wickframe_shell"
	// OpenPath opens its url parameter, an http or https URL, in the system
	// browser.
	OpenPath = "/desktop/open"

	secretCookie = "wickframe_desktop"
)

// Gate holds one launch's code and secret.
type Gate struct {
	secret string
	open   func(string)
	now    func() time.Time

	mu      sync.Mutex
	code    string
	expires time.Time
}

// NewGate returns a gate whose OpenPath calls open, and the path the window
// opens at.
func NewGate(open func(string), now func() time.Time) (*Gate, string) {
	g := &Gate{secret: random(), code: random(), open: open, now: now}
	g.expires = now().Add(HandoffTTL)
	return g, HandoffPrefix + g.code
}

func random() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

// spend reports whether code is the unspent, unexpired code, and spends it.
func (g *Gate) spend(code string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	ok := g.code != "" && g.now().Before(g.expires) && subtle.ConstantTimeCompare([]byte(code), []byte(g.code)) == 1
	if ok {
		g.code = ""
	}
	return ok
}

// Wrap serves the handoff and OpenPath, and passes next only the requests
// that carry this launch's secret.
func (g *Gate) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code, ok := strings.CutPrefix(r.URL.Path, HandoffPrefix); ok {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			if r.Method != http.MethodGet || !g.spend(code) {
				http.NotFound(w, r)
				return
			}
			// Not Secure: webviews disagree on whether http://127.0.0.1 is a
			// secure context, and one that drops the cookie locks the window out.
			http.SetCookie(w, &http.Cookie{Name: secretCookie, Value: g.secret, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode}) //nolint:gosec // see above
			http.SetCookie(w, &http.Cookie{Name: ShellCookie, Value: "desktop", Path: "/", SameSite: http.SameSiteStrictMode})                 //nolint:gosec // see above; the web UI reads it
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		c, err := r.Cookie(secretCookie)
		if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(g.secret)) != 1 {
			http.Error(w, "Open Wickframe from its desktop app.", http.StatusForbidden)
			return
		}
		if r.URL.Path == OpenPath {
			u, err := url.Parse(r.URL.Query().Get("url"))
			if r.Method != http.MethodPost || err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
				http.Error(w, "want a POST with an http or https url", http.StatusBadRequest)
				return
			}
			g.open(u.String())
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
