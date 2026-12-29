// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/oauth2"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// OIDC is the OpenID Connect issuer users sign in with (FR-USER-03).
type OIDC struct {
	Issuer, ClientID, ClientSecret string
	// Name is what the sign-in button calls the issuer.
	Name   string
	Scopes []string
	// RedirectURLs are the callback URLs registered at the issuer; a sign-in
	// uses the one at the request's host, exactly.
	RedirectURLs []string
	Policy       identity.OIDCPolicy
	Client       *http.Client // reaches the issuer

	mu       sync.Mutex
	provider *oidc.Provider
}

// oidcFlow is a sign-in started at the issuer, kept in the session until its
// callback: state and nonce bind the callback and ID token to this browser,
// and the PKCE verifier the code (RFC 7636).
type oidcFlow struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Redirect string `json:"redirect"`
	Link     string `json:"link,omitempty"` // the user linking the identity, not signing in
	Expires  int64  `json:"expires"`        // Unix s
}

const (
	sessionOIDC = "oidc"
	oidcFlowTTL = 10 * time.Minute
	// tokenSkew is how far the issuer's clock may be from ours.
	tokenSkew = time.Minute
)

// providerFor discovers the issuer once it answers, so a server starts while
// its issuer is down.
func (o *OIDC) providerFor(ctx context.Context) (*oidc.Provider, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider == nil {
		p, err := oidc.NewProvider(oidc.ClientContext(ctx, o.Client), o.Issuer)
		if err != nil {
			return nil, fmt.Errorf("discover %s: %w", o.Issuer, err)
		}
		o.provider = p
	}
	return o.provider, nil
}

func (o *OIDC) oauth(p *oidc.Provider, redirect string) *oauth2.Config {
	scopes := []string{oidc.ScopeOpenID}
	for _, sc := range o.Scopes {
		if sc != oidc.ScopeOpenID {
			scopes = append(scopes, sc)
		}
	}
	return &oauth2.Config{ClientID: o.ClientID, ClientSecret: o.ClientSecret, Endpoint: p.Endpoint(), RedirectURL: redirect, Scopes: scopes}
}

// redirectFor returns the redirect URL at host, if one is registered.
func (o *OIDC) redirectFor(host string) (string, bool) {
	i := slices.IndexFunc(o.RedirectURLs, func(u string) bool {
		p, err := url.Parse(u)
		return err == nil && p.Host == host
	})
	if i < 0 {
		return "", false
	}
	return o.RedirectURLs[i], true
}

// verify checks an ID token's signature against the issuer's keys, its
// issuer, audience, expiry and issue time, and its nonce.
func (o *OIDC) verify(ctx context.Context, p *oidc.Provider, raw, nonce string, now time.Time) (identity.OIDCClaims, error) {
	v := p.Verifier(&oidc.Config{ClientID: o.ClientID, Now: func() time.Time { return now.Add(-tokenSkew) }})
	tok, err := v.Verify(oidc.ClientContext(ctx, o.Client), raw)
	if err != nil {
		return identity.OIDCClaims{}, fmt.Errorf("verify the ID token: %w", err)
	}
	var c struct {
		AZP               string `json:"azp"`
		Email             string `json:"email"`
		EmailVerified     bool   `json:"email_verified"`
		PreferredUsername string `json:"preferred_username"`
	}
	if err := tok.Claims(&c); err != nil {
		return identity.OIDCClaims{}, fmt.Errorf("read the ID token: %w", err)
	}
	switch {
	case subtle.ConstantTimeCompare([]byte(tok.Nonce), []byte(nonce)) != 1:
		return identity.OIDCClaims{}, errors.New("the ID token's nonce is not this sign-in's")
	case tok.IssuedAt.After(now.Add(tokenSkew)):
		return identity.OIDCClaims{}, errors.New("the ID token is issued in the future")
	case len(tok.Audience) > 1 && c.AZP != o.ClientID:
		return identity.OIDCClaims{}, errors.New("the ID token is for other parties too, not authorized for this one")
	}
	return identity.OIDCClaims{Issuer: tok.Issuer, Subject: tok.Subject, Email: c.Email, EmailVerified: c.EmailVerified, PreferredUsername: c.PreferredUsername}, nil
}

func random() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

type oidcStartInput struct {
	Link bool `query:"link" doc:"Link the identity to the signed-in user, rather than sign in with it; needs a recent sign-in."`
	host string
}

// Resolve takes the request's host, which a header field cannot.
func (in *oidcStartInput) Resolve(ctx huma.Context) []error {
	in.host = ctx.Host()
	return nil
}

type redirectOutput struct {
	Location string `header:"Location"`
}

type oidcCallbackInput struct {
	Code  string `query:"code"`
	State string `query:"state"`
	Error string `query:"error" doc:"The issuer's error code, when the sign-in failed there."`
}

func registerOIDC(api huma.API, s Services, h authHelpers) {
	enabled := func() error {
		if err := h.serverOnly(); err != nil {
			return err
		}
		if s.OIDC == nil {
			return huma.Error404NotFound("single sign-on is not set up")
		}
		return nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "startOIDC",
		Hidden:      true, // a browser navigation, not an API call (docs/guide/auth.md)
		Method:      http.MethodGet,
		Path:        "/api/v1/session/oidc/start",
		Summary:     "Sign in with single sign-on",
		Description: "Sends the browser to the OpenID Connect issuer, with PKCE and a state and nonce bound to this session. " +
			"The issuer sends it back to the callback, which signs in the user linked to the identity. With link, it links the identity to the signed-in user instead.",
		Tags:          []string{"Session"},
		DefaultStatus: http.StatusFound,
		Errors:        []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusBadGateway},
		Metadata:      allow(public),
	}, func(ctx context.Context, in *oidcStartInput) (*redirectOutput, error) {
		if err := enabled(); err != nil {
			return nil, err
		}
		redirect, ok := s.OIDC.redirectFor(in.host)
		if !ok {
			return nil, huma.Error404NotFound("single sign-on has no callback registered at " + in.host)
		}
		flow := oidcFlow{State: random(), Nonce: random(), Verifier: oauth2.GenerateVerifier(), Redirect: redirect, Expires: s.Clock.Now().Add(oidcFlowTTL).Unix()}
		if in.Link {
			if actor(ctx).ID == (id.ID{}) {
				return nil, huma.Error401Unauthorized("sign in first, to link an identity to your account")
			}
			if err := h.recent(ctx); err != nil {
				return nil, err
			}
			flow.Link = actor(ctx).ID.String()
		}
		p, err := s.OIDC.providerFor(ctx)
		if err != nil {
			s.Log.ErrorContext(ctx, "reach the OpenID Connect issuer", "err", err)
			return nil, huma.Error502BadGateway("the single sign-on issuer did not answer")
		}
		b, _ := json.Marshal(flow)
		s.Sessions.Put(ctx, sessionOIDC, string(b))
		u := s.OIDC.oauth(p, redirect).AuthCodeURL(flow.State, oidc.Nonce(flow.Nonce), oauth2.S256ChallengeOption(flow.Verifier))
		return &redirectOutput{Location: u}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "finishOIDC",
		Hidden:        true, // a browser navigation, not an API call (docs/guide/auth.md)
		Method:        http.MethodGet,
		Path:          "/api/v1/session/oidc/callback",
		Summary:       "Finish single sign-on",
		Description:   "Where the issuer sends the browser back. It sends the browser on to the app: signed in, or to the sign-in page with an error.",
		Tags:          []string{"Session"},
		DefaultStatus: http.StatusFound,
		Errors:        []int{http.StatusNotFound},
		Metadata:      allow(public),
	}, func(ctx context.Context, in *oidcCallbackInput) (*redirectOutput, error) {
		if err := enabled(); err != nil {
			return nil, err
		}
		var flow oidcFlow
		raw := s.Sessions.PopString(ctx, sessionOIDC)
		fail := func(reason string, err error) (*redirectOutput, error) {
			if err != nil {
				s.Log.WarnContext(ctx, "single sign-on failed", "reason", reason, "err", err)
			}
			action, target := audit.SignIn, ""
			if flow.Link != "" {
				action, target = audit.OIDCLink, "user:"+flow.Link
			}
			s.record(ctx, audit.Entry{Action: action, Target: target, Outcome: audit.Failure, Detail: map[string]string{"method": "oidc", "reason": reason}})
			if flow.Link != "" {
				return &redirectOutput{Location: "/settings/security?error=" + url.QueryEscape(reason)}, nil
			}
			return &redirectOutput{Location: "/?signInError=" + url.QueryEscape(reason)}, nil
		}
		switch {
		case raw == "" || json.Unmarshal([]byte(raw), &flow) != nil:
			return fail("no single sign-on was started in this browser", nil)
		case subtle.ConstantTimeCompare([]byte(in.State), []byte(flow.State)) != 1:
			return fail("the sign-in is not the one this browser started", nil)
		case s.Clock.Now().Unix() > flow.Expires:
			return fail("the sign-in took too long", nil)
		case in.Error != "":
			return fail("the issuer refused: "+in.Error, nil)
		}
		p, err := s.OIDC.providerFor(ctx)
		if err != nil {
			return fail("the issuer did not answer", err)
		}
		tok, err := s.OIDC.oauth(p, flow.Redirect).Exchange(oidc.ClientContext(ctx, s.OIDC.Client), in.Code, oauth2.VerifierOption(flow.Verifier))
		if err != nil {
			return fail("the issuer refused the code", err)
		}
		rawID, _ := tok.Extra("id_token").(string)
		claims, err := s.OIDC.verify(ctx, p, rawID, flow.Nonce, s.Clock.Now())
		if err != nil {
			return fail("the ID token is not valid", err)
		}
		if flow.Link != "" {
			u := actor(ctx)
			if u.ID.String() != flow.Link {
				return fail("the user who started linking is not signed in", nil)
			}
			oi, err := s.Identity.LinkOIDC(ctx, u, claims)
			if errors.Is(err, identity.ErrIdentityTaken) {
				return fail(err.Error(), nil)
			}
			if err != nil {
				return nil, h.internal(ctx, "link an identity", err)
			}
			s.record(ctx, audit.Entry{Action: audit.OIDCLink, Target: "user:" + u.ID.String(), Outcome: audit.Success, Detail: map[string]string{"identity": oi.ID.String(), "issuer": oi.Issuer}})
			return &redirectOutput{Location: "/settings/security"}, nil
		}
		u, created, err := s.Identity.SignInOIDC(ctx, claims, s.OIDC.Policy)
		if errors.Is(err, identity.ErrNoAccount) {
			return fail(err.Error(), nil)
		}
		if err != nil {
			return nil, h.internal(ctx, "sign in with single sign-on", err)
		}
		if created {
			s.record(ctx, audit.Entry{Actor: u.ID, Action: audit.UserCreate, Target: "user:" + u.ID.String(), Outcome: audit.Success, Detail: map[string]string{"username": u.Username, "role": string(u.Role), "method": "oidc"}})
		}
		if err := h.signIn(ctx, u); err != nil {
			return nil, h.internal(ctx, "start a session", err)
		}
		s.record(ctx, audit.Entry{Actor: u.ID, Action: audit.SignIn, Target: "user:" + u.ID.String(), Outcome: audit.Success, Detail: map[string]string{"method": "oidc"}})
		return &redirectOutput{Location: "/"}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "unlinkOIDC",
		Method:        http.MethodDelete,
		Path:          "/api/v1/session/oidc-identities/{id}",
		Summary:       "Unlink a single sign-on identity",
		Description:   "Unlinks one of the signed-in user's identities at the issuer. Needs a recent sign-in.",
		Tags:          []string{"Session"},
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusForbidden, http.StatusNotFound},
		Metadata:      allowSession(),
	}, func(ctx context.Context, in *idPath) (*struct{}, error) {
		if err := h.serverOnly(); err != nil {
			return nil, err
		}
		if err := h.recent(ctx); err != nil {
			return nil, err
		}
		oid, err := id.Parse(in.ID)
		if err != nil {
			return nil, huma.Error404NotFound("no identity " + in.ID)
		}
		if err := s.Identity.UnlinkOIDC(ctx, actor(ctx), oid); err != nil {
			return nil, identityError(ctx, s, "unlink identity", err)
		}
		s.record(ctx, audit.Entry{Action: audit.OIDCUnlink, Target: "user:" + actor(ctx).ID.String(), Outcome: audit.Success, Detail: map[string]string{"identity": in.ID}})
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "linkUserOIDC",
		Method:        http.MethodPost,
		Path:          "/api/v1/users/{id}/oidc-identities",
		Summary:       "Link a single sign-on identity to a user",
		Description:   "Links the issuer's subject to a user, so they can sign in with it. The subject is the issuer's ID of the person, not their email.",
		Tags:          []string{"Users"},
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
		Metadata:      allow(admin),
	}, func(ctx context.Context, in *linkUserInput) (*struct{}, error) {
		if err := enabled(); err != nil {
			return nil, err
		}
		uid, err := id.Parse(in.ID)
		if err != nil {
			return nil, huma.Error404NotFound("no user " + in.ID)
		}
		oi, err := s.Identity.AdminLinkOIDC(ctx, actor(ctx), uid, s.OIDC.Issuer, in.Body.Subject)
		if err != nil {
			return nil, identityError(ctx, s, "link identity", err)
		}
		s.record(ctx, audit.Entry{Action: audit.OIDCLink, Target: "user:" + uid.String(), Outcome: audit.Success, Detail: map[string]string{"identity": oi.ID.String(), "issuer": oi.Issuer}})
		return &struct{}{}, nil
	})
}

type linkUserInput struct {
	ID   string `path:"id" format:"uuid"`
	Body struct {
		Subject string `json:"subject" minLength:"1" maxLength:"255" doc:"The issuer's sub claim of the person."`
	}
}
