// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/amanuelmr/wickframe/internal/api/httpapi"
	"github.com/amanuelmr/wickframe/internal/config"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// SessionCookie is the session cookie's name. The __Host- prefix makes a
// browser keep it only if it is Secure, has Path=/ and no Domain, so another
// subdomain cannot set it (ADR-0014).
const SessionCookie = "__Host-wf_session"

// sessionExpiry is how often expired sessions are deleted.
const sessionExpiry = time.Hour

// sessionStore is a store's scs session store.
type sessionStore interface {
	scs.CtxStore
	DeleteExpired(ctx context.Context, now time.Time) (int64, error)
}

// newSessions returns server mode's sessions, kept in st.
func newSessions(st sessionStore, c config.Auth, log *slog.Logger) (*scs.SessionManager, error) {
	idle, err := time.ParseDuration(c.Session.IdleTimeout)
	if err != nil {
		return nil, err //nolint:wrapcheck // config validated it
	}
	life, err := time.ParseDuration(c.Session.Lifetime)
	if err != nil {
		return nil, err //nolint:wrapcheck // config validated it
	}
	m := scs.New()
	m.Store = st
	m.IdleTimeout, m.Lifetime = idle, life
	m.Cookie.Name = SessionCookie
	m.Cookie.Path = "/"
	m.Cookie.Secure = true
	m.Cookie.HttpOnly = true
	m.Cookie.SameSite = http.SameSiteLaxMode
	m.Cookie.Persist = true
	m.ErrorFunc = func(w http.ResponseWriter, r *http.Request, err error) {
		log.ErrorContext(r.Context(), "session", logx.KeyErr, err)
		http.Error(w, "", http.StatusInternalServerError)
	}
	return m, nil
}

// expireSessions deletes expired sessions every sessionExpiry until ctx ends.
func expireSessions(ctx context.Context, st sessionStore, clk clock.Clock, log *slog.Logger) error {
	t := time.NewTicker(sessionExpiry)
	defer t.Stop()
	for {
		if _, err := st.DeleteExpired(ctx, clk.Now()); err != nil && ctx.Err() == nil {
			log.Warn("delete expired sessions", logx.KeyErr, err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// crossOrigin refuses an unsafe request made by a page from another origin,
// by its Sec-Fetch-Site or Origin header (ADR-0014, 11-security T4); the
// site's other origins, such as the Vite dev server, are trusted.
func crossOrigin(origins []string, next http.Handler) http.Handler {
	p := http.NewCrossOriginProtection()
	for _, o := range origins {
		if err := p.AddTrustedOrigin(o); err != nil {
			panic(err) // the site's origins are well formed
		}
	}
	return p.Handler(next)
}

// signInMethods returns the passkey relying party and single sign-on issuer
// the configuration sets up, if any.
func signInMethods(c config.Config) (*webauthn.WebAuthn, *httpapi.OIDC, error) {
	var passkeys *webauthn.WebAuthn
	if rpID, origins := c.Passkeys(); rpID != "" {
		enforced := webauthn.TimeoutConfig{Enforce: true, Timeout: 5 * time.Minute}
		var err error
		passkeys, err = webauthn.New(&webauthn.Config{
			RPID: rpID, RPDisplayName: "Wickframe", RPOrigins: origins,
			Timeouts: webauthn.TimeoutsConfig{Login: enforced, Registration: enforced},
		})
		if err != nil {
			return nil, nil, fmt.Errorf("auth.passkeys: %w", err)
		}
	}
	o := c.Auth.OIDC
	if o.Issuer == "" {
		return passkeys, nil, nil
	}
	return passkeys, &httpapi.OIDC{
		Issuer: o.Issuer, ClientID: o.ClientID, ClientSecret: o.ClientSecret, Name: o.Name, Scopes: o.Scopes, RedirectURLs: c.RedirectURLs(),
		Policy: identity.OIDCPolicy{CreateUsers: o.CreateUsers, AllowedDomains: o.AllowedDomains},
		Client: &http.Client{Timeout: 10 * time.Second},
	}, nil
}
