// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // RFC 6238's default
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/descope/virtualwebauthn"
	"github.com/go-jose/go-jose/v4"
)

const (
	clientID     = "wickframe"
	clientSecret = "client-secret"
)

// issuer is an OpenID Connect issuer in this process: discovery, keys and a
// token endpoint that checks the client, redirect URL and PKCE verifier.
type issuer struct {
	*httptest.Server
	key, rogue *rsa.PrivateKey
	mu         sync.Mutex
	grants     map[string]grant
}

// grant is what a code issued at the issuer's sign-in page is for.
type grant struct {
	challenge, redirect string
	claims              map[string]any
	rogue               bool // sign the ID token with a key not in the issuer's keys
}

func newIssuer(t *testing.T) *issuer {
	t.Helper()
	iss := &issuer{grants: map[string]grant{}}
	var err error
	if iss.key, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	if iss.rogue, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.MarshalWrite(w, map[string]any{
			"issuer": iss.URL, "authorization_endpoint": iss.URL + "/authorize", "token_endpoint": iss.URL + "/token", "jwks_uri": iss.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"}, "response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.MarshalWrite(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &iss.key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		iss.mu.Lock()
		g, ok := iss.grants[r.PostForm.Get("code")]
		delete(iss.grants, r.PostForm.Get("code"))
		iss.mu.Unlock()
		id, secret, basic := r.BasicAuth()
		if !basic {
			id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
		}
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || id != clientID || secret != clientSecret || r.PostForm.Get("redirect_uri") != g.redirect ||
			g.challenge == "" || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		key := iss.key
		if g.rogue {
			key = iss.rogue
		}
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}}, (&jose.SignerOptions{}).WithType("JWT"))
		if err != nil {
			t.Error(err)
			return
		}
		payload, _ := json.Marshal(g.claims)
		obj, err := signer.Sign(payload)
		if err != nil {
			t.Error(err)
			return
		}
		raw, _ := obj.CompactSerialize()
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 300, "id_token": raw})
	})
	iss.Server = httptest.NewServer(mux)
	t.Cleanup(iss.Close)
	return iss
}

// authorize is the issuer's sign-in page: given where the start sent the
// browser, it issues a code for claims, over the defaults for the request,
// and returns the callback path it sends the browser back to.
func (iss *issuer) authorize(t *testing.T, location string, claims map[string]any, edit func(*grant)) string {
	t.Helper()
	u, err := url.Parse(location)
	if err != nil || !strings.HasPrefix(location, iss.URL+"/authorize?") {
		t.Fatalf("the start sent the browser to %q, not the issuer", location)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("client_id") != clientID ||
		!strings.Contains(q.Get("scope"), "openid") || q.Get("nonce") == "" || q.Get("state") == "" {
		t.Fatalf("authorization request %v lacks PKCE S256, the client, openid, a nonce or a state", q)
	}
	now := time.Now()
	all := map[string]any{"iss": iss.URL, "aud": clientID, "exp": now.Add(5 * time.Minute).Unix(), "iat": now.Unix(), "nonce": q.Get("nonce")}
	for k, v := range claims {
		all[k] = v
	}
	g := grant{challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), claims: all}
	if edit != nil {
		edit(&g)
	}
	code := random(t)
	iss.mu.Lock()
	iss.grants[code] = g
	iss.mu.Unlock()
	cb, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		t.Fatal(err)
	}
	cb.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	return cb.RequestURI()
}

func random(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// start begins single sign-on in c and returns where it sends the browser.
func start(c *client, link bool) string {
	c.t.Helper()
	path := "/api/v1/session/oidc/start"
	if link {
		path += "?link=true"
	}
	c.must(http.StatusFound, http.MethodGet, path, nil, nil)
	return c.header.Get("Location")
}

// oidcSignIn signs in through the issuer with claims and returns where the
// callback sends the browser.
func oidcSignIn(c *client, iss *issuer, link bool, claims map[string]any, edit func(*grant)) string {
	c.t.Helper()
	cb := iss.authorize(c.t, start(c, link), claims, edit)
	c.must(http.StatusFound, http.MethodGet, cb, nil, nil)
	return c.header.Get("Location")
}

type sessionUser struct {
	User *struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	} `json:"user"`
	SignIn struct {
		OIDC     string `json:"oidc"`
		Passkeys bool   `json:"passkeys"`
	} `json:"signIn"`
}

func whoami(c *client) sessionUser {
	c.t.Helper()
	var s sessionUser
	c.must(http.StatusOK, http.MethodGet, "/api/v1/session", nil, &s)
	return s
}

func oidcServer(t *testing.T, iss *issuer, set map[string]any) server {
	t.Helper()
	all := map[string]any{"server.publicURL": "$BASE", "auth.oidc.issuer": iss.URL, "auth.oidc.clientID": clientID, "auth.oidc.clientSecret": clientSecret, "auth.oidc.name": "Test IdP"}
	for k, v := range set {
		all[k] = v
	}
	return startServer(t, all)
}

func TestOIDCSignInFRUSER03(t *testing.T) {
	iss := newIssuer(t)
	s := oidcServer(t, iss, nil)
	root := s.setUp(t)
	ann := addAnn(root)
	ident := map[string]any{"sub": "ann-at-idp", "email": "ann@example.com", "email_verified": true}

	if got := whoami(s.client(t)).SignIn.OIDC; got != "Test IdP" {
		t.Errorf("session signIn.oidc = %q, want the configured name", got)
	}
	c := s.client(t)
	if loc := oidcSignIn(c, iss, false, ident, nil); !strings.HasPrefix(loc, "/signin?error=") || whoami(c).User != nil {
		t.Fatalf("an identity linked to no one, with users not made = %q, want refused", loc)
	}
	root.must(http.StatusNoContent, http.MethodPost, "/api/v1/users/"+ann.ID+"/oidc-identities", map[string]string{"subject": "ann-at-idp"}, nil)

	t.Run("a linked identity signs in, in a new session", func(t *testing.T) {
		c := s.client(t)
		cb := iss.authorize(t, start(c, false), ident, nil)
		started := c.cookie.Value
		c.must(http.StatusFound, http.MethodGet, cb, nil, nil)
		if loc := c.header.Get("Location"); loc != "/" {
			t.Fatalf("callback sent the browser to %q, want /", loc)
		}
		if c.cookie.Value == started {
			t.Error("signing in kept the session ID the sign-in started in")
		}
		if u := whoami(c).User; u == nil || u.ID != ann.ID {
			t.Errorf("signed in as %+v, want ann", u)
		}
		// The flow is used up.
		c.must(http.StatusFound, http.MethodGet, cb, nil, nil)
		if loc := c.header.Get("Location"); !strings.HasPrefix(loc, "/signin?error=") {
			t.Errorf("the callback again = %q, want refused", loc)
		}
	})

	for name, tc := range map[string]struct {
		claims map[string]any
		edit   func(*grant)
	}{
		"a token signed with another key":    {edit: func(g *grant) { g.rogue = true }},
		"a token for another client":         {claims: map[string]any{"aud": "someone-else"}},
		"a token for others not authorizing": {claims: map[string]any{"aud": []string{"someone-else", clientID}}},
		"a token from another issuer":        {claims: map[string]any{"iss": "https://evil.example.com"}},
		"an expired token":                   {claims: map[string]any{"exp": time.Now().Add(-2 * time.Minute).Unix()}},
		"a token issued in the future":       {claims: map[string]any{"iat": time.Now().Add(5 * time.Minute).Unix()}},
		"another sign-in's nonce":            {claims: map[string]any{"nonce": "not-this-one"}},
		"a code without its PKCE challenge":  {edit: func(g *grant) { g.challenge = "" }},
	} {
		t.Run(name+" is refused", func(t *testing.T) {
			c := s.client(t)
			claims := map[string]any{}
			for k, v := range ident {
				claims[k] = v
			}
			for k, v := range tc.claims {
				claims[k] = v
			}
			if loc := oidcSignIn(c, iss, false, claims, tc.edit); !strings.HasPrefix(loc, "/signin?error=") || whoami(c).User != nil {
				t.Errorf("callback sent the browser to %q, want refused", loc)
			}
		})
	}

	t.Run("a callback with another state is refused", func(t *testing.T) {
		c := s.client(t)
		cb := iss.authorize(t, start(c, false), ident, nil)
		u, _ := url.Parse(cb)
		q := u.Query()
		q.Set("state", "forged")
		u.RawQuery = q.Encode()
		c.must(http.StatusFound, http.MethodGet, u.RequestURI(), nil, nil)
		if loc := c.header.Get("Location"); !strings.HasPrefix(loc, "/signin?error=") || whoami(c).User != nil {
			t.Errorf("callback sent the browser to %q, want refused", loc)
		}
	})

	t.Run("a code issued to another browser is refused by its PKCE verifier", func(t *testing.T) {
		victim, attacker := s.client(t), s.client(t)
		cb := iss.authorize(t, start(attacker, false), ident, nil)
		code := strings.SplitN(strings.SplitN(cb, "code=", 2)[1], "&", 2)[0]
		victimStart, _ := url.Parse(start(victim, false))
		victim.must(http.StatusFound, http.MethodGet, "/api/v1/session/oidc/callback?code="+code+"&state="+url.QueryEscape(victimStart.Query().Get("state")), nil, nil)
		if loc := victim.header.Get("Location"); !strings.HasPrefix(loc, "/signin?error=") || whoami(victim).User != nil {
			t.Errorf("callback sent the browser to %q, want refused", loc)
		}
	})

	t.Run("a signed-in user links an identity, which then signs in as them", func(t *testing.T) {
		if loc := oidcSignIn(root, iss, true, map[string]any{"sub": "root-at-idp"}, nil); loc != "/settings/security" {
			t.Fatalf("linking sent the browser to %q", loc)
		}
		if loc := oidcSignIn(root, iss, true, ident, nil); !strings.Contains(loc, "error=") {
			t.Errorf("linking ann's identity to root = %q, want refused", loc)
		}
		c := s.client(t)
		if loc := oidcSignIn(c, iss, false, map[string]any{"sub": "root-at-idp"}, nil); loc != "/" || whoami(c).User.Username != "root" {
			t.Errorf("signing in with root's identity = %q as %+v", loc, whoami(c).User)
		}
		if code, _ := s.client(t).do(http.MethodGet, "/api/v1/session/oidc/start?link=true", nil); code != http.StatusUnauthorized {
			t.Errorf("linking while signed out = %d, want 401", code)
		}
	})

	t.Run("every attempt is in the audit log", func(t *testing.T) {
		var log struct {
			Items []struct {
				Action  string            `json:"action"`
				Outcome string            `json:"outcome"`
				Detail  map[string]string `json:"detail"`
			} `json:"items"`
		}
		root.must(http.StatusOK, http.MethodGet, "/api/v1/audit?limit=200", nil, &log)
		var ok, failed int
		for _, e := range log.Items {
			if e.Action == "sign_in" && e.Detail["method"] == "oidc" {
				if e.Outcome == "success" {
					ok++
				} else {
					failed++
				}
			}
		}
		if ok < 2 || failed < 10 {
			t.Errorf("oidc sign-ins in the audit log: %d succeeded, %d failed", ok, failed)
		}
	})
}

func TestOIDCNeverLinksAnAccountByEmail(t *testing.T) {
	iss := newIssuer(t)
	s := oidcServer(t, iss, map[string]any{"auth.oidc.createUsers": true})
	root := s.setUp(t)
	rootID := whoami(root).User.ID
	c := s.client(t)
	loc := oidcSignIn(c, iss, false, map[string]any{"sub": "someone", "email": "root@example.com", "email_verified": true, "preferred_username": "root"}, nil)
	u := whoami(c).User
	if loc != "/" || u == nil || u.ID == rootID || u.Username != "root-2" {
		t.Fatalf("an identity naming root's username and email = %q, %+v; want a new member, not root", loc, u)
	}
}

// totpCode is an RFC 6238 code of key's secret, steps away from now.
func totpCode(t *testing.T, secret string, steps int64) string {
	t.Helper()
	key, err := base32Decode(secret)
	if err != nil {
		t.Fatal(err)
	}
	return hotp(key, time.Now().Unix()/30+steps)
}

func TestTOTPSecondFactorFRUSER04(t *testing.T) {
	s := startServer(t, nil)
	root := s.setUp(t)
	var setup struct {
		Secret string `json:"secret"`
	}
	root.must(http.StatusOK, http.MethodPost, "/api/v1/session/totp/setup", nil, &setup)
	var codes struct {
		Codes []string `json:"codes"`
	}
	root.must(http.StatusOK, http.MethodPost, "/api/v1/session/totp", map[string]string{"code": totpCode(t, setup.Secret, 0)}, &codes)
	if len(codes.Codes) != 10 {
		t.Fatalf("%d recovery codes, want 10", len(codes.Codes))
	}

	signIn := func(code string) (int, string) {
		return s.client(t).do(http.MethodPost, "/api/v1/session", map[string]string{"username": "root", "password": adminPassword, "code": code})
	}
	if code, body := signIn(""); code != http.StatusUnauthorized || !strings.Contains(body, "body.code") {
		t.Fatalf("sign-in without a code = %d %s, want a 401 naming body.code", code, body)
	}
	next := totpCode(t, setup.Secret, 1)
	if code, body := signIn(next); code != http.StatusOK {
		t.Fatalf("sign-in with a code = %d %s", code, body)
	}
	if code, _ := signIn(next); code != http.StatusUnauthorized {
		t.Errorf("the same code again = %d, want 401", code)
	}
	if code, _ := signIn(codes.Codes[0]); code != http.StatusOK {
		t.Errorf("sign-in with a recovery code = %d", code)
	}
	if code, _ := signIn(codes.Codes[0]); code != http.StatusUnauthorized {
		t.Errorf("the same recovery code again = %d, want 401", code)
	}
	if code, _ := s.client(t).do(http.MethodPost, "/api/v1/session", map[string]string{"username": "root", "password": "wrong password", "code": totpCode(t, setup.Secret, 0)}); code != http.StatusUnauthorized {
		t.Errorf("a code with a wrong password = %d, want 401", code)
	}
	var security struct {
		TOTP              bool `json:"totp"`
		RecoveryCodesLeft int  `json:"recoveryCodesLeft"`
	}
	root.must(http.StatusOK, http.MethodGet, "/api/v1/session/security", nil, &security)
	if !security.TOTP || security.RecoveryCodesLeft != 9 {
		t.Errorf("security = %+v, want TOTP on with 9 codes left", security)
	}
}

// passkeyServer runs server mode at localhost, which passkeys need as a
// domain.
func passkeyServer(t *testing.T) (server, virtualwebauthn.RelyingParty) {
	t.Helper()
	s := startServer(t, map[string]any{"server.publicURL": "$LOCALHOST"})
	s.base = strings.Replace(s.base, "127.0.0.1", "localhost", 1)
	return s, virtualwebauthn.RelyingParty{ID: "localhost", Name: "Wickframe", Origin: s.base}
}

func TestPasskeysFRUSER04(t *testing.T) {
	s, rp := passkeyServer(t)
	root := s.setUp(t)
	if !whoami(root).SignIn.Passkeys {
		t.Fatal("the session does not offer passkeys")
	}

	auth := virtualwebauthn.NewAuthenticator()
	cred := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
	var opts map[string]any
	root.must(http.StatusOK, http.MethodPost, "/api/v1/session/passkeys/options", nil, &opts)
	if sel, _ := opts["authenticatorSelection"].(map[string]any); sel["userVerification"] != "required" || sel["residentKey"] != "required" {
		t.Errorf("creation options %v do not require a verified, discoverable passkey", opts["authenticatorSelection"])
	}
	b, _ := json.Marshal(opts)
	att, err := virtualwebauthn.ParseAttestationOptions(string(b))
	if err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err := json.Unmarshal([]byte(virtualwebauthn.CreateAttestationResponse(rp, auth, cred, *att)), &response); err != nil {
		t.Fatal(err)
	}
	var added struct {
		ID string `json:"id"`
	}
	root.must(http.StatusCreated, http.MethodPost, "/api/v1/session/passkeys", map[string]any{"name": "laptop", "credential": response}, &added)
	auth.Options.UserHandle = []byte(att.UserID)
	auth.AddCredential(cred)

	signIn := func(c *client, cred virtualwebauthn.Credential) int {
		t.Helper()
		var opts map[string]any
		c.must(http.StatusOK, http.MethodPost, "/api/v1/session/passkey/options", nil, &opts)
		if opts["userVerification"] != "required" {
			t.Errorf("request options %v do not require user verification", opts)
		}
		b, _ := json.Marshal(opts)
		asn, err := virtualwebauthn.ParseAssertionOptions(string(b))
		if err != nil {
			t.Fatal(err)
		}
		var response map[string]any
		if err := json.Unmarshal([]byte(virtualwebauthn.CreateAssertionResponse(rp, auth, cred, *asn)), &response); err != nil {
			t.Fatal(err)
		}
		code, _ := c.do(http.MethodPost, "/api/v1/session/passkey", map[string]any{"credential": response})
		return code
	}

	c := s.client(t)
	cred.Counter = 5
	if code := signIn(c, cred); code != http.StatusOK || whoami(c).User.Username != "root" {
		t.Fatalf("sign-in with the passkey = %d", code)
	}
	cred.Counter = 3
	if code := signIn(s.client(t), cred); code != http.StatusUnauthorized {
		t.Errorf("a passkey whose counter went back = %d, want 401", code)
	}
	cred.Counter = 6
	unverified := auth
	unverified.Options.UserNotVerified = true
	auth, unverified = unverified, auth
	if code := signIn(s.client(t), cred); code != http.StatusUnauthorized {
		t.Errorf("a passkey that did not verify its user = %d, want 401", code)
	}
	auth = unverified
	if code := signIn(s.client(t), cred); code != http.StatusOK {
		t.Errorf("sign-in at a higher counter = %d", code)
	}

	root.must(http.StatusNoContent, http.MethodPatch, "/api/v1/session/passkeys/"+added.ID, map[string]string{"name": "work laptop"}, nil)
	var security struct {
		Passkeys []struct {
			Name string `json:"name"`
		} `json:"passkeys"`
	}
	root.must(http.StatusOK, http.MethodGet, "/api/v1/session/security", nil, &security)
	if len(security.Passkeys) != 1 || security.Passkeys[0].Name != "work laptop" {
		t.Errorf("passkeys = %+v", security.Passkeys)
	}
	root.must(http.StatusNoContent, http.MethodDelete, "/api/v1/session/passkeys/"+added.ID, nil, nil)
	cred.Counter = 7
	if code := signIn(s.client(t), cred); code != http.StatusUnauthorized {
		t.Errorf("a removed passkey = %d, want 401", code)
	}
}

func base32Decode(s string) ([]byte, error) {
	return base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s) //nolint:wrapcheck // a test helper
}

// hotp is the RFC 4226 code of a counter.
func hotp(key []byte, counter int64) string {
	mac := hmac.New(sha1.New, key)
	_ = binary.Write(mac, binary.BigEndian, counter)
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[off:off+4])&0x7fffffff)%1_000_000)
}
