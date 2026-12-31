// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/api/httpapi"
	"github.com/amanuelmr/wickframe/internal/identity"
)

const adminPassword = "admin password 1"

// demoAlert is an alert on the fake market's price.
var demoAlert = map[string]any{
	"name": "over 1", "instrument": "fake:DEMO", "tf": "1m", "policy": "once",
	"condition": map[string]any{"op": "greater_than", "a": map[string]any{"kind": "price"}, "b": map[string]any{"kind": "value", "value": 1}},
}

// server is Wickframe in server mode, run by startServer.
type server struct {
	base  string // http://127.0.0.1:port
	token string // the setup token it logged
	stop  func()
}

// startServer runs Wickframe in server mode on loopback with the keys set,
// over the default SQLite database unless they say otherwise.
func startServer(t *testing.T, set map[string]any) server {
	t.Helper()
	base, logs, stop := runServer(t, set)
	m := regexp.MustCompile(`setup token ([A-Za-z0-9_-]+)`).FindStringSubmatch(logs.String())
	if m == nil {
		t.Fatalf("no setup token in the logs:\n%s", logs.String())
	}
	return server{base: base, token: m[1], stop: stop}
}

// runServer runs Wickframe in server mode, with a new secret key unless set
// has one, until the test ends or stop is called, and returns its URL and logs.
// A value of set "$BASE" is the URL, and "$LOCALHOST" the URL at localhost.
func runServer(t *testing.T, set map[string]any) (base string, logs *syncBuffer, stop func()) {
	t.Helper()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	all := map[string]any{"mode": "server", "security.secretKey": base64.StdEncoding.EncodeToString(key)}
	maps.Copy(all, set)
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range all {
		switch v {
		case "$BASE":
			all[k] = "http://" + ln.Addr().String()
		case "$LOCALHOST":
			all[k] = "http://" + strings.Replace(ln.Addr().String(), "127.0.0.1", "localhost", 1)
		}
	}
	logs = new(syncBuffer)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	opts := options(t, t.TempDir(), all) // before stop's cleanup, which must close the database before the directory is removed
	go func() { done <- Run(ctx, ln, opts, slog.New(slog.NewTextHandler(logs, nil))) }()
	stop = sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run = %v", err)
		}
	})
	t.Cleanup(stop)
	waitReady(t, ln.Addr().String())
	return "http://" + ln.Addr().String(), logs, stop
}

// client is a browser of one session: it keeps the session cookie, which Go's
// cookie jar would not send over http as it is Secure.
type client struct {
	t      *testing.T
	base   string
	cookie *http.Cookie
	bearer string      // an API token to send
	header http.Header // of the last response
}

// noRedirects answers a redirect, as the browser would follow it, rather than
// following it.
var noRedirects = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (s server) client(t *testing.T) *client { return &client{t: t, base: s.base} }

// do sends a request as a same-origin page would, and returns the status and
// body.
func (c *client) do(method, path string, body any, header ...string) (int, string) {
	c.t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		r = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(c.t.Context(), method, c.base+path, r)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", c.base)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	for i := 0; i+1 < len(header); i += 2 {
		if header[i+1] == "" {
			req.Header.Del(header[i])
		} else {
			req.Header.Set(header[i], header[i+1])
		}
	}
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	res, err := noRedirects.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	c.header = res.Header
	for _, k := range res.Cookies() {
		if k.Name == SessionCookie {
			c.cookie = k
		}
	}
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// must sends a request that must answer want, and decodes its body into out.
func (c *client) must(want int, method, path string, body, out any, header ...string) {
	c.t.Helper()
	code, got := c.do(method, path, body, header...)
	if code != want {
		c.t.Fatalf("%s %s = %d %s, want %d", method, path, code, got, want)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(got), out); err != nil {
			c.t.Fatalf("%s %s: %v in %s", method, path, err, got)
		}
	}
}

type apiUser struct {
	ID      string `json:"id"`
	Role    string `json:"role"`
	Version int32  `json:"version"`
}

// setUp makes the first admin and returns their signed-in client.
func (s server) setUp(t *testing.T) *client {
	t.Helper()
	c := s.client(t)
	c.must(http.StatusOK, http.MethodPost, "/api/v1/setup", map[string]string{"token": s.token, "username": "root", "password": adminPassword}, nil)
	return c
}

// signIn returns a new client signed in as username.
func (s server) signIn(t *testing.T, username, password string) *client {
	t.Helper()
	c := s.client(t)
	c.must(http.StatusOK, http.MethodPost, "/api/v1/session", map[string]string{"username": username, "password": password}, nil)
	return c
}

// addAnn has admin add the member ann, whose password is "ann password", and
// returns her.
func addAnn(admin *client) apiUser {
	var u apiUser
	admin.must(http.StatusCreated, http.MethodPost, "/api/v1/users", map[string]string{"username": "ann", "password": "ann password", "role": "member"}, &u)
	return u
}

// runAuthSuite runs the server-mode security tests (ADR-0014 Confirmation,
// 11-security T2-T5), each on a server started with the keys settings returns.
func runAuthSuite(t *testing.T, settings func(t *testing.T) map[string]any) {
	t.Run("everything but signing in needs a session", func(t *testing.T) {
		s := startServer(t, settings(t))
		c := s.client(t)
		var session struct {
			Mode          string `json:"mode"`
			SetupRequired bool   `json:"setupRequired"`
		}
		c.must(http.StatusOK, http.MethodGet, "/api/v1/session", nil, &session)
		if session.Mode != "server" || !session.SetupRequired {
			t.Errorf("session = %+v, want server mode needing setup", session)
		}
		for _, path := range []string{"/api/v1/layouts", "/api/v1/watchlists", "/api/v1/sources", "/api/v1/users", "/api/v1/candles?instrument=fake:DEMO&tf=1m"} {
			if code, body := c.do(http.MethodGet, path, nil); code != http.StatusUnauthorized {
				t.Errorf("GET %s signed out = %d %s, want 401", path, code, body)
			}
		}
		_, res, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(s.base, "http")+"/api/v1/ws",
			&websocket.DialOptions{Subprotocols: []string{"wickframe.v1"}})
		if res != nil {
			_ = res.Body.Close()
		}
		if err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
			t.Errorf("WebSocket signed out = %v, %v, want 401", res, err)
		}
	})

	t.Run("setup needs the logged token once and sets a __Host- cookie", func(t *testing.T) {
		s := startServer(t, settings(t))
		c := s.client(t)
		if code, body := c.do(http.MethodPost, "/api/v1/setup", map[string]string{"token": "wrong", "username": "root", "password": adminPassword}); code != http.StatusForbidden {
			t.Fatalf("setup with a wrong token = %d %s, want 403", code, body)
		}
		c.must(http.StatusOK, http.MethodPost, "/api/v1/setup", map[string]string{"token": s.token, "username": "root", "password": adminPassword}, nil)
		k := c.cookie
		if k == nil || !k.Secure || !k.HttpOnly || k.SameSite != http.SameSiteLaxMode || k.Path != "/" || k.Domain != "" {
			t.Errorf("session cookie = %+v, want __Host-wf_session, Secure, HttpOnly, SameSite=Lax, Path=/ and no Domain", k)
		}
		var me struct {
			User *apiUser `json:"user"`
		}
		c.must(http.StatusOK, http.MethodGet, "/api/v1/session", nil, &me)
		if me.User == nil || me.User.Role != "admin" || me.User.ID != identity.PersonalOwner.String() {
			t.Errorf("signed-in user = %+v, want the personal owner as admin", me.User)
		}
		if code, body := s.client(t).do(http.MethodPost, "/api/v1/setup", map[string]string{"token": s.token, "username": "evil", "password": adminPassword}); code != http.StatusForbidden {
			t.Errorf("setup again with the used token = %d %s, want 403", code, body)
		}
	})

	t.Run("signing in starts a new session, so a planted one is worthless", func(t *testing.T) {
		s := startServer(t, settings(t))
		s.setUp(t)
		c := s.signIn(t, "root", adminPassword)
		planted := *c.cookie
		c.must(http.StatusOK, http.MethodPost, "/api/v1/session", map[string]string{"username": "root", "password": adminPassword}, nil)
		if c.cookie.Value == planted.Value {
			t.Fatal("signing in kept the session token it was sent")
		}
		old := s.client(t)
		old.cookie = &planted
		if code, _ := old.do(http.MethodGet, "/api/v1/layouts", nil); code != http.StatusUnauthorized {
			t.Errorf("the token from before signing in = %d, want 401", code)
		}
		c.must(http.StatusOK, http.MethodGet, "/api/v1/layouts", nil, nil)
	})

	t.Run("a page from another origin cannot change anything", func(t *testing.T) {
		s := startServer(t, settings(t))
		c := s.setUp(t)
		body := map[string]any{"id": "019b4a6e-0000-7000-8000-000000000001", "name": "x", "sections": []any{}}
		// A browser that sends Sec-Fetch-Site, and an older one that sends only Origin.
		for _, h := range [][]string{{"Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site"}, {"Origin", "https://evil.example", "Sec-Fetch-Site", ""}} {
			if code, got := c.do(http.MethodPost, "/api/v1/watchlists", body, h...); code != http.StatusForbidden {
				t.Errorf("POST with %q = %d %s, want 403", h, code, got)
			}
			if code, got := c.do(http.MethodDelete, "/api/v1/session", nil, h...); code != http.StatusForbidden {
				t.Errorf("signing out with %q = %d %s, want 403", h, code, got)
			}
		}
		c.must(http.StatusCreated, http.MethodPost, "/api/v1/watchlists", body, nil)
		c.must(http.StatusOK, http.MethodGet, "/api/v1/layouts", nil, nil, "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site")
	})

	t.Run("one user cannot reach another's layouts, drawings, watchlists, alerts or channels", func(t *testing.T) {
		s := startServer(t, settings(t))
		admin := s.setUp(t)
		addAnn(admin)
		ann := s.signIn(t, "ann", "ann password")

		var layouts struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		admin.must(http.StatusOK, http.MethodGet, "/api/v1/layouts", nil, &layouts)
		lid := layouts.Items[0].ID
		var watchlists struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		admin.must(http.StatusOK, http.MethodGet, "/api/v1/watchlists", nil, &watchlists)
		wid := watchlists.Items[0].ID
		var al struct {
			ID string `json:"id"`
		}
		admin.must(http.StatusCreated, http.MethodPost, "/api/v1/alerts", demoAlert, &al)
		var ch struct {
			ID string `json:"id"`
		}
		admin.must(http.StatusCreated, http.MethodPost, "/api/v1/notification-channels", map[string]any{
			"kind": "ntfy", "name": "phone", "settings": map[string]string{"server": "https://ntfy.invalid", "topic": "t"}, "secrets": map[string]string{"token": "tk_admin"},
		}, &ch)
		const did = "019b4a6e-0000-7000-8000-0000000000d1"
		admin.must(http.StatusOK, http.MethodPost, "/api/v1/drawings:batchUpdate", map[string]any{
			"layout": lid, "instrument": "fake:DEMO",
			"upserts": []any{map[string]any{
				"id": did, "tool": "horizontal_line", "anchors": []any{map[string]any{"t": 0, "p": 1}},
				"style": map[string]any{"color": "ink", "width": 1, "dash": false}, "v": 1, "z": 0, "locked": false, "hidden": false, "version": 0,
			}},
		}, nil)

		for _, r := range []struct {
			method, path string
			body         any
		}{
			{http.MethodGet, "/api/v1/layouts/" + lid, nil},
			{http.MethodPatch, "/api/v1/layouts/" + lid, map[string]string{"name": "mine"}},
			{http.MethodDelete, "/api/v1/layouts/" + lid, nil},
			{http.MethodGet, "/api/v1/drawings?layout=" + lid + "&instrument=fake:DEMO", nil},
			{http.MethodPost, "/api/v1/drawings:batchUpdate", map[string]any{"layout": lid, "instrument": "fake:DEMO", "deletes": []any{map[string]any{"id": did, "version": 1}}}},
			{http.MethodGet, "/api/v1/watchlists/" + wid, nil},
			{http.MethodPatch, "/api/v1/watchlists/" + wid, map[string]string{"name": "mine"}},
			{http.MethodPut, "/api/v1/watchlists/" + wid + "/items", map[string]any{"sections": []any{map[string]any{"name": "", "items": []string{}}}}},
			{http.MethodDelete, "/api/v1/watchlists/" + wid, nil},
			{http.MethodGet, "/api/v1/alerts/" + al.ID, nil},
			{http.MethodPut, "/api/v1/alerts/" + al.ID, demoAlert},
			{http.MethodPost, "/api/v1/alerts/" + al.ID + ":pause", nil},
			{http.MethodPost, "/api/v1/alerts/" + al.ID + ":resume", nil},
			{http.MethodGet, "/api/v1/alerts/" + al.ID + "/events", nil},
			{http.MethodDelete, "/api/v1/alerts/" + al.ID, nil},
			{http.MethodGet, "/api/v1/notification-channels/" + ch.ID, nil},
			{http.MethodPatch, "/api/v1/notification-channels/" + ch.ID, map[string]string{"name": "mine"}},
			{http.MethodPost, "/api/v1/notification-channels/" + ch.ID + ":test", nil},
			{http.MethodDelete, "/api/v1/notification-channels/" + ch.ID, nil},
		} {
			if code, body := ann.do(r.method, r.path, r.body, "If-Match", `"1"`); code != http.StatusNotFound {
				t.Errorf("ann: %s %s = %d %s, want 404", r.method, r.path, code, body)
			}
		}
		var annLayouts struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		var annAlerts struct {
			Items []map[string]any `json:"items"`
		}
		ann.must(http.StatusOK, http.MethodGet, "/api/v1/alerts", nil, &annAlerts)
		if len(annAlerts.Items) != 0 {
			t.Errorf("ann's alerts = %+v, want none", annAlerts.Items)
		}
		withChannel := maps.Clone(demoAlert)
		withChannel["channels"] = []string{ch.ID}
		if code, body := ann.do(http.MethodPost, "/api/v1/alerts", withChannel); code != http.StatusUnprocessableEntity || !strings.Contains(body, "body.channels") {
			t.Errorf("ann: an alert with admin's channel = %d %s, want 422 at body.channels", code, body)
		}
		ann.must(http.StatusOK, http.MethodGet, "/api/v1/notification-channels", nil, &annAlerts)
		if len(annAlerts.Items) != 0 {
			t.Errorf("ann's channels = %+v, want none", annAlerts.Items)
		}
		hook := map[string]any{"kind": "webhook", "name": "events", "settings": map[string]string{"url": "https://hooks.invalid/w", "events": "source.down"}}
		if code, body := ann.do(http.MethodPost, "/api/v1/notification-channels", hook); code != http.StatusForbidden {
			t.Errorf("ann: a webhook of source events = %d %s, want 403", code, body)
		}
		admin.must(http.StatusCreated, http.MethodPost, "/api/v1/notification-channels", hook, nil)
		ann.must(http.StatusOK, http.MethodGet, "/api/v1/layouts", nil, &annLayouts)
		if len(annLayouts.Items) != 1 || annLayouts.Items[0].ID == lid {
			t.Errorf("ann's layouts = %+v, want only her own", annLayouts.Items)
		}
		admin.must(http.StatusOK, http.MethodGet, "/api/v1/layouts/"+lid, nil, nil)
		for _, r := range [][2]string{{http.MethodGet, "/api/v1/users"}, {http.MethodPost, "/api/v1/sources"}, {http.MethodPost, "/api/v1/users"}} {
			if code, body := ann.do(r[0], r[1], map[string]string{}); code != http.StatusForbidden {
				t.Errorf("ann: %s %s = %d %s, want 403", r[0], r[1], code, body)
			}
		}
	})

	t.Run("failed sign-ins lock the account and are limited per address", func(t *testing.T) {
		s := startServer(t, settings(t))
		s.setUp(t)
		c := s.client(t)
		for range identity.LockAfter {
			if code, _ := c.do(http.MethodPost, "/api/v1/session", map[string]string{"username": "root", "password": "wrong password"}); code != http.StatusUnauthorized {
				t.Fatalf("a wrong password = %d, want 401", code)
			}
		}
		code, locked := c.do(http.MethodPost, "/api/v1/session", map[string]string{"username": "root", "password": adminPassword})
		_, unknown := c.do(http.MethodPost, "/api/v1/session", map[string]string{"username": "nobody", "password": adminPassword})
		if code != http.StatusUnauthorized || locked != unknown {
			t.Errorf("the right password while locked = %d %s, want the 401 an unknown user gets: %s", code, locked, unknown)
		}
		for range 10 {
			code, _ = c.do(http.MethodPost, "/api/v1/session", map[string]string{"username": "nobody", "password": "x"})
		}
		if code != http.StatusTooManyRequests {
			t.Errorf("sign-in attempt %d in a minute = %d, want 429", identity.LockAfter+12, code)
		}
	})

	t.Run("the audit log records security events, never a secret, for admins", func(t *testing.T) {
		s := startServer(t, settings(t))
		root := s.setUp(t)
		_, _ = s.client(t).do(http.MethodPost, "/api/v1/session", map[string]string{"username": "root", "password": "not the password"})
		ann := addAnn(root)
		root.must(http.StatusOK, http.MethodPatch, "/api/v1/users/"+ann.ID, map[string]string{"role": "admin"}, nil, "If-Match", `"1"`)
		var tok struct {
			Token struct {
				ID string `json:"id"`
			} `json:"token"`
			Secret string `json:"secret"`
		}
		root.must(http.StatusCreated, http.MethodPost, "/api/v1/tokens", map[string]any{"name": "CI", "scopes": []string{"read"}}, &tok)
		root.must(http.StatusNoContent, http.MethodDelete, "/api/v1/tokens/"+tok.Token.ID, nil, nil)
		root.must(http.StatusNoContent, http.MethodPut, "/api/v1/session/password", map[string]string{"current": adminPassword, "password": adminPassword + "!"}, nil)

		code, body := root.do(http.MethodGet, "/api/v1/audit?pageSize=200", nil, "User-Agent", "audit-test")
		if code != http.StatusOK {
			t.Fatalf("GET /api/v1/audit = %d %s", code, body)
		}
		for _, secret := range []string{adminPassword, "not the password", "ann password", tok.Secret} {
			if strings.Contains(body, secret) {
				t.Errorf("the audit log holds the secret %q", secret)
			}
		}
		var log struct {
			Items []struct {
				Action    string `json:"action"`
				Outcome   string `json:"outcome"`
				IP        string `json:"ip"`
				UserAgent string `json:"userAgent"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(body), &log); err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(log.Items))
		for _, e := range log.Items {
			got = append(got, e.Action+"/"+e.Outcome)
			if e.IP != "127.0.0.1" || e.UserAgent == "" {
				t.Errorf("%s from %q, %q; want the client's address and user agent", e.Action, e.IP, e.UserAgent)
			}
		}
		want := []string{"password_change/success", "token_revoke/success", "token_create/success", "role_change/success", "user_create/success", "sign_in/failure", "setup/success"}
		if !slices.Equal(got, want) {
			t.Errorf("audit actions, newest first = %q, want %q", got, want)
		}

		root.must(http.StatusOK, http.MethodPatch, "/api/v1/users/"+ann.ID, map[string]string{"role": "member"}, nil, "If-Match", `"2"`)
		member := s.signIn(t, "ann", "ann password")
		if code, _ := member.do(http.MethodGet, "/api/v1/audit", nil); code != http.StatusForbidden {
			t.Errorf("a member reading the audit log = %d, want 403", code)
		}
	})

	t.Run("an export imports into another account and back unchanged", func(t *testing.T) {
		s := startServer(t, settings(t))
		root := s.setUp(t)
		addAnn(root)
		ann := s.signIn(t, "ann", "ann password")
		const lid = "019b4a6e-0000-7000-8000-0000000000a1"
		root.must(http.StatusCreated, http.MethodPost, "/api/v1/layouts", map[string]any{
			"id": lid, "name": "Swing",
			"doc": map[string]any{"panes": []any{map[string]any{
				"instrument": "fake:DEMO", "tf": "1h", "type": "line", "volume": true,
				"indicators": []any{map[string]any{"id": "sma", "params": map[string]any{"length": 20}}},
			}}},
		}, nil)
		// A text label, and a position for a tool of three anchors.
		for i, instrument := range []string{"fake:DEMO", "binance:BTCUSDT"} {
			tool, anchors := "text", []any{map[string]any{"t": 1_767_225_600_000, "p": 1.5}}
			if i == 1 {
				tool, anchors = "position", append(anchors, map[string]any{"t": 1_767_229_200_000, "p": 1.8}, map[string]any{"t": 1_767_229_200_000, "p": 1.4})
			}
			root.must(http.StatusOK, http.MethodPost, "/api/v1/drawings:batchUpdate", map[string]any{
				"layout": lid, "instrument": instrument,
				"upserts": []any{map[string]any{
					"id": "019b4a6e-0000-7000-8000-0000000000d" + strconv.Itoa(i), "tool": tool,
					"anchors": anchors, "text": "note " + strconv.Itoa(i),
					"style": map[string]any{"color": "series-2", "width": 1, "dash": true}, "v": 1, "z": int32(i), "locked": true, "hidden": false, "version": 0,
				}},
			}, nil)
		}
		root.must(http.StatusCreated, http.MethodPost, "/api/v1/watchlists", map[string]any{
			"id": "019b4a6e-0000-7000-8000-0000000000b1", "name": "Majors",
			"sections": []any{map[string]any{"name": "", "items": []string{"fake:DEMO"}}, map[string]any{"name": "Crypto", "items": []string{"binance:BTCUSDT"}}},
		}, nil)

		var paused struct {
			ID string `json:"id"`
		}
		root.must(http.StatusCreated, http.MethodPost, "/api/v1/alerts", demoAlert, &paused)
		root.must(http.StatusOK, http.MethodPost, "/api/v1/alerts/"+paused.ID+":pause", nil, nil)
		code, exported := root.do(http.MethodGet, "/api/v1/export", nil)
		if code != http.StatusOK {
			t.Fatalf("GET /api/v1/export = %d %s", code, exported)
		}
		var archive map[string]any
		if err := json.Unmarshal([]byte(exported), &archive); err != nil {
			t.Fatal(err)
		}
		if archive["format"] != "wickframe-export" || archive["version"] != float64(2) {
			t.Errorf("archive format %v, version %v", archive["format"], archive["version"])
		}
		var counts struct {
			Layouts    int `json:"layouts"`
			Watchlists int `json:"watchlists"`
			Alerts     int `json:"alerts"`
		}
		ann.must(http.StatusOK, http.MethodPost, "/api/v1/import", archive, &counts)
		if counts.Layouts != 1 || counts.Watchlists != 1 || counts.Alerts != 1 {
			t.Errorf("imported %+v, want the one layout, watchlist and alert", counts)
		}
		var annAlerts struct {
			Items []struct {
				Status string `json:"status"`
			} `json:"items"`
		}
		ann.must(http.StatusOK, http.MethodGet, "/api/v1/alerts", nil, &annAlerts)
		if len(annAlerts.Items) != 1 || annAlerts.Items[0].Status != "paused" {
			t.Errorf("imported alerts = %+v, want the paused one, still paused", annAlerts.Items)
		}
		var again map[string]any
		ann.must(http.StatusOK, http.MethodGet, "/api/v1/export", nil, &again)
		for _, a := range []map[string]any{archive, again} {
			delete(a, "exportedAt")
			for _, l := range a["layouts"].([]any) { //nolint:forcetypeassert // the archive's schema
				l.(map[string]any)["default"] = false //nolint:forcetypeassert // the archive's schema
			}
		}
		if diff := cmp.Diff(archive, again); diff != "" {
			t.Errorf("ann's export differs from the one she imported (-root +ann):\n%s", diff)
		}

		root.must(http.StatusOK, http.MethodPost, "/api/v1/import", archive, nil)
		var names struct {
			Items []struct {
				Name string `json:"name"`
			} `json:"items"`
		}
		root.must(http.StatusOK, http.MethodGet, "/api/v1/layouts", nil, &names)
		if got := names.Items; len(got) != 2 || got[0].Name != "Swing" || got[1].Name != "Swing (2)" {
			t.Errorf("root's layouts after importing their own export = %+v, want Swing and Swing (2)", got)
		}

		archive["version"] = 3
		if code, body := ann.do(http.MethodPost, "/api/v1/import", archive); code != http.StatusUnprocessableEntity || !strings.Contains(body, "newer") {
			t.Errorf("a newer archive = %d %s, want 422", code, body)
		}
		archive["version"], archive["format"] = 2, "something-else"
		if code, _ := ann.do(http.MethodPost, "/api/v1/import", archive); code != http.StatusUnprocessableEntity {
			t.Errorf("another format = %d, want 422", code)
		}
	})

	t.Run("signing out, a new password and a new role end sessions at once", func(t *testing.T) {
		s := startServer(t, settings(t))
		s.setUp(t)
		one, two := s.signIn(t, "root", adminPassword), s.signIn(t, "root", adminPassword)
		one.must(http.StatusNoContent, http.MethodPut, "/api/v1/session/password", map[string]string{"current": adminPassword, "password": adminPassword + "!"}, nil)
		if code, _ := two.do(http.MethodGet, "/api/v1/layouts", nil); code != http.StatusUnauthorized {
			t.Errorf("another session after a password change = %d, want 401", code)
		}
		one.must(http.StatusOK, http.MethodGet, "/api/v1/layouts", nil, nil)

		ann := addAnn(one)
		annc := s.signIn(t, "ann", "ann password")
		one.must(http.StatusOK, http.MethodPatch, "/api/v1/users/"+ann.ID, map[string]string{"role": "admin"}, nil, "If-Match", `"1"`)
		if code, _ := annc.do(http.MethodGet, "/api/v1/layouts", nil); code != http.StatusUnauthorized {
			t.Errorf("ann's session after her role changed = %d, want 401", code)
		}

		one.must(http.StatusNoContent, http.MethodDelete, "/api/v1/session", nil, nil)
		if code, _ := one.do(http.MethodGet, "/api/v1/layouts", nil); code != http.StatusUnauthorized {
			t.Errorf("the session after signing out = %d, want 401", code)
		}
	})
}

func TestServerModeSecurityOnSQLite(t *testing.T) {
	runAuthSuite(t, func(*testing.T) map[string]any { return nil })
}

func TestSignInLimitsFollowXForwardedForOnlyFromATrustedProxy(t *testing.T) {
	attempt := func(c *client, i int) int {
		code, _ := c.do(http.MethodPost, "/api/v1/session", map[string]string{"username": "nobody", "password": "x"},
			"X-Forwarded-For", "198.51.100."+strconv.Itoa(i))
		return code
	}
	s := startServer(t, nil)
	c := s.client(t)
	code := 0
	for i := range 11 {
		code = attempt(c, i)
	}
	if code != http.StatusTooManyRequests {
		t.Errorf("attempt 11 from an untrusted client naming a new address each time = %d, want 429", code)
	}

	s = startServer(t, map[string]any{"server.trustedProxies": []string{"127.0.0.0/8"}})
	c = s.client(t)
	for i := range 11 {
		if code := attempt(c, i); code != http.StatusUnauthorized {
			t.Fatalf("attempt %d from client %d behind a trusted proxy = %d, want 401", i+1, i, code)
		}
	}
}

func TestEveryRouteEnforcesItsTokenScope(t *testing.T) {
	s := startServer(t, nil)
	admin := s.setUp(t)
	token := func(scopes ...string) *client {
		var out struct {
			Secret string `json:"secret"`
		}
		admin.must(http.StatusCreated, http.MethodPost, "/api/v1/tokens", map[string]any{"name": "test", "scopes": scopes}, &out)
		c := s.client(t)
		c.bearer = out.Secret
		return c
	}
	all := token("read", "write", "alerts", "admin")
	without := map[identity.Scope]*client{
		identity.ScopeRead:   token("write", "alerts", "admin"),
		identity.ScopeWrite:  token("read", "alerts", "admin"),
		identity.ScopeAdmin:  token("read", "write", "alerts"),
		identity.ScopeAlerts: token("read", "write", "admin"),
	}
	params := regexp.MustCompile(`\{[A-Za-z]+\}`)
	n := 0
	for path, item := range httpapi.New(http.NewServeMux(), httpapi.Services{}).OpenAPI().Paths {
		url := params.ReplaceAllString(path, "019b4a6e-0000-7000-8000-0000000000f1")
		for _, op := range []*huma.Operation{item.Get, item.Post, item.Put, item.Patch, item.Delete} {
			if op == nil {
				continue
			}
			need := httpapi.RequiredScope(op)
			if need == "" {
				continue
			}
			n++
			if reads := op.Method == http.MethodGet; reads && need == identity.ScopeWrite || !reads && need == identity.ScopeRead {
				t.Errorf("%s %s needs the %s scope", op.Method, path, need)
			}
			if alerts := strings.HasPrefix(path, "/api/v1/alerts") || strings.HasPrefix(path, "/api/v1/notification-"); alerts != (need == identity.ScopeAlerts) {
				t.Errorf("%s %s needs the %s scope, want alerts exactly for the alerts and notification operations", op.Method, path, need)
			}
			if session, _ := op.Metadata["session"].(bool); session {
				if code, body := all.do(op.Method, url, map[string]any{}); code != http.StatusForbidden {
					t.Errorf("%s %s with an API token = %d %s, want 403: only a session may", op.Method, path, code, body)
				}
				continue
			}
			if code, body := without[need].do(op.Method, url, map[string]any{}); code != http.StatusForbidden {
				t.Errorf("%s %s with a token lacking %s = %d %s, want 403", op.Method, path, need, code, body)
			}
			if code, body := all.do(op.Method, url, map[string]any{}); code == http.StatusForbidden || code == http.StatusUnauthorized {
				t.Errorf("%s %s with every scope = %d %s, want it let through", op.Method, path, code, body)
			}
		}
	}
	if n < 30 {
		t.Errorf("checked %d operations, want them all", n)
	}
}

func TestAnAPITokenIsRefusedAtOnceWhenRevoked(t *testing.T) {
	s := startServer(t, nil)
	admin := s.setUp(t)
	var out struct {
		Token struct {
			ID string `json:"id"`
		} `json:"token"`
		Secret string `json:"secret"`
	}
	admin.must(http.StatusCreated, http.MethodPost, "/api/v1/tokens", map[string]any{"name": "CI", "scopes": []string{"read"}}, &out)
	c := s.client(t)
	c.bearer = out.Secret
	c.must(http.StatusOK, http.MethodGet, "/api/v1/layouts", nil, nil)
	var listed struct {
		Items []map[string]any `json:"items"`
	}
	admin.must(http.StatusOK, http.MethodGet, "/api/v1/tokens", nil, &listed)
	if len(listed.Items) != 1 || listed.Items[0]["secret"] != nil || strings.Contains(fmt.Sprint(listed.Items), out.Secret) {
		t.Errorf("listed tokens = %+v, want one, without its secret", listed.Items)
	}
	admin.must(http.StatusNoContent, http.MethodDelete, "/api/v1/tokens/"+out.Token.ID, nil, nil)
	if code, _ := c.do(http.MethodGet, "/api/v1/layouts", nil); code != http.StatusUnauthorized {
		t.Errorf("the revoked token = %d, want 401", code)
	}
	c.bearer = "wf_" + strings.Repeat("0", 32) + "_nope"
	if code, _ := c.do(http.MethodGet, "/api/v1/layouts", nil); code != http.StatusUnauthorized {
		t.Errorf("an unknown token = %d, want 401", code)
	}
}
