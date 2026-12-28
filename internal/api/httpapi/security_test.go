// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // RFC 6238's default
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/alexedwards/scs/v2/memstore"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/password"
	"github.com/amanuelmr/wickframe/internal/platform/secret"
	"github.com/amanuelmr/wickframe/internal/store/sqlite"
)

const rootPassword = "root password 1"

// authServer is the API in server mode on a fake clock, with root set up.
type authServer struct {
	url string
	clk *clock.Fake
}

func newAuthServer(t *testing.T) authServer {
	t.Helper()
	store, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "wickframe.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Now())
	keys, err := secret.NewKeyring(secret.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	ids, err := identity.NewService(store, clk, password.Params{Memory: 64, Time: 1, Threads: 1}, keys)
	if err != nil {
		t.Fatal(err)
	}
	token, err := ids.SetupToken(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ids.Setup(t.Context(), token, "root", rootPassword); err != nil {
		t.Fatal(err)
	}
	sessions := scs.New()
	sessions.Store = memstore.New()
	passkeys, err := webauthn.New(&webauthn.Config{RPID: "localhost", RPDisplayName: "Wickframe", RPOrigins: []string{"http://localhost"}})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	srv := httptest.NewServer(sessions.LoadAndSave(mux))
	t.Cleanup(srv.Close)
	New(mux, Services{
		Identity: ids, Sessions: sessions, Passkeys: passkeys, Clock: clk, Log: slog.New(slog.DiscardHandler),
		OIDC:           &OIDC{Name: "IdP", RedirectURLs: []string{srv.URL + "/api/v1/session/oidc/callback"}},
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
	})
	return authServer{url: srv.URL, clk: clk}
}

// browser is a client keeping its session cookie.
type browser struct {
	t   *testing.T
	url string
	c   *http.Client
}

func (a authServer) browser(t *testing.T) *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: t, url: a.url, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// do sends a request from the client address from, and returns the status
// and body.
func (b *browser) do(method, path, body, from string) (int, string) {
	b.t.Helper()
	req, err := http.NewRequestWithContext(b.t.Context(), method, b.url+path, strings.NewReader(body))
	if err != nil {
		b.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if from != "" {
		req.Header.Set("X-Forwarded-For", from)
	}
	res, err := b.c.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	got, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(got)
}

func (b *browser) must(want int, method, path, body string) string {
	b.t.Helper()
	code, got := b.do(method, path, body, "")
	if code != want {
		b.t.Fatalf("%s %s = %d %s, want %d", method, path, code, got, want)
	}
	return got
}

func (b *browser) cookie() string {
	u, _ := http.NewRequest(http.MethodGet, b.url, nil) //nolint:noctx // only parses the URL
	for _, c := range b.c.Jar.Cookies(u.URL) {
		return c.Value
	}
	return ""
}

func code(secret string, at time.Time, steps int64) string {
	key, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	mac := hmac.New(sha1.New, key)
	_ = binary.Write(mac, binary.BigEndian, at.Unix()/30+steps)
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[off:off+4])&0x7fffffff)%1_000_000)
}

// enableTOTP turns on root's authenticator app and returns its secret.
func enableTOTP(t *testing.T, a authServer, b *browser) string {
	t.Helper()
	var setup struct{ Secret string }
	if err := json.Unmarshal([]byte(b.must(http.StatusOK, http.MethodPost, "/api/v1/session/totp/setup", "")), &setup); err != nil {
		t.Fatal(err)
	}
	b.must(http.StatusOK, http.MethodPost, "/api/v1/session/totp", `{"code":"`+code(setup.Secret, a.clk.Now(), 0)+`"}`)
	return setup.Secret
}

func TestChangingHowYouSignInNeedsASignInInTheLastFiveMinutes(t *testing.T) {
	a := newAuthServer(t)
	b := a.browser(t)
	b.must(http.StatusOK, http.MethodPost, "/api/v1/session", `{"username":"root","password":"`+rootPassword+`"}`)
	signedIn := b.cookie()
	var security struct {
		RecentUntil *time.Time `json:"recentUntil"`
	}
	if err := json.Unmarshal([]byte(b.must(http.StatusOK, http.MethodGet, "/api/v1/session/security", "")), &security); err != nil || security.RecentUntil == nil {
		t.Fatalf("security after signing in = %+v, %v, want recentUntil", security, err)
	}
	secret := enableTOTP(t, a, b)
	if b.cookie() == signedIn {
		t.Error("turning on the authenticator app kept the session ID")
	}

	a.clk.Advance(recentAuth + time.Second)
	for _, op := range [][2]string{
		{http.MethodPost, "/api/v1/session/totp/setup"},
		{http.MethodDelete, "/api/v1/session/totp"},
		{http.MethodPost, "/api/v1/session/recovery-codes"},
		{http.MethodPost, "/api/v1/session/passkeys/options"},
		{http.MethodDelete, "/api/v1/session/passkeys/01890000-0000-7000-8000-000000000000"},
		{http.MethodDelete, "/api/v1/session/oidc-identities/01890000-0000-7000-8000-000000000000"},
		{http.MethodGet, "/api/v1/session/oidc/start?link=true"},
	} {
		if code, body := b.do(op[0], op[1], "", ""); code != http.StatusForbidden || !strings.Contains(body, "confirm it is you") {
			t.Errorf("%s %s %v after signing in = %d %s, want 403", op[0], op[1], recentAuth+time.Second, code, body)
		}
	}
	security.RecentUntil = nil
	if err := json.Unmarshal([]byte(b.must(http.StatusOK, http.MethodGet, "/api/v1/session/security", "")), &security); err != nil || security.RecentUntil != nil {
		t.Errorf("security later = %+v, %v, want no recentUntil", security, err)
	}

	if code, _ := b.do(http.MethodPost, "/api/v1/session/reauth", `{"password":"wrong password"}`, ""); code != http.StatusUnauthorized {
		t.Errorf("reauth with a wrong password = %d, want 401", code)
	}
	before := b.cookie()
	b.must(http.StatusNoContent, http.MethodPost, "/api/v1/session/reauth", `{"code":"`+code(secret, a.clk.Now(), 1)+`"}`)
	if b.cookie() == before {
		t.Error("confirming who you are kept the session ID")
	}
	b.must(http.StatusNoContent, http.MethodDelete, "/api/v1/session/totp", "")

	a.clk.Advance(recentAuth + time.Second)
	b.must(http.StatusNoContent, http.MethodPost, "/api/v1/session/reauth", `{"password":"`+rootPassword+`"}`)
	b.must(http.StatusOK, http.MethodPost, "/api/v1/session/totp/setup", "")
}

func TestSecondFactorCodesAreLimitedPerUserFromAnyAddress(t *testing.T) {
	a := newAuthServer(t)
	b := a.browser(t)
	b.must(http.StatusOK, http.MethodPost, "/api/v1/session", `{"username":"root","password":"`+rootPassword+`"}`)
	secret := enableTOTP(t, a, b)

	signIn := func(code, from string) int {
		s, _ := a.browser(t).do(http.MethodPost, "/api/v1/session", `{"username":"root","password":"`+rootPassword+`","code":"`+code+`"}`, from)
		return s
	}
	if s, body := a.browser(t).do(http.MethodPost, "/api/v1/session", `{"username":"root","password":"`+rootPassword+`"}`, ""); s != http.StatusUnauthorized || !strings.Contains(body, "body.code") {
		t.Fatalf("sign-in without a code = %d %s, want a 401 naming body.code", s, body)
	}
	wrong := code(secret, a.clk.Now(), 5)
	for i := range codeAttempts {
		if s := signIn(wrong, fmt.Sprintf("192.0.2.%d", i)); s != http.StatusUnauthorized {
			t.Fatalf("wrong code %d = %d, want 401", i, s)
		}
	}
	if s := signIn(code(secret, a.clk.Now(), 1), "198.51.100.1"); s != http.StatusTooManyRequests {
		t.Fatalf("a right code after %d wrong ones from other addresses = %d, want 429", codeAttempts, s)
	}
	a.clk.Advance(codeAttemptsWindow)
	if s := signIn(code(secret, a.clk.Now(), 0), "198.51.100.1"); s != http.StatusOK {
		t.Fatalf("a right code after the window = %d, want 200", s)
	}
}
