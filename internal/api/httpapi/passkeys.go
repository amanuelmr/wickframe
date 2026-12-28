// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

const sessionPasskey = "passkey"

// passkeyUser is a user as the WebAuthn library sees them: the user handle
// is their ID, which names no one.
type passkeyUser struct {
	identity.User
	creds []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return u.ID[:] }
func (u passkeyUser) WebAuthnName() string                       { return u.Username }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.Username }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

// credential decodes a stored passkey, with its stored sign count.
func credential(p identity.Passkey) (webauthn.Credential, error) {
	var c webauthn.Credential
	if err := json.Unmarshal(p.Credential, &c); err != nil {
		return c, err //nolint:wrapcheck // the caller names the passkey
	}
	c.Authenticator.SignCount = p.SignCount
	return c, nil
}

func (s Services) passkeyUser(ctx context.Context, u identity.User) (passkeyUser, error) {
	ps, err := s.Identity.Passkeys(ctx, u)
	if err != nil {
		return passkeyUser{}, err //nolint:wrapcheck // logged by the caller
	}
	pu := passkeyUser{User: u}
	for _, p := range ps {
		c, err := credential(p)
		if err != nil {
			return passkeyUser{}, err
		}
		pu.creds = append(pu.creds, c)
	}
	return pu, nil
}

type passkey struct {
	ID         string     `json:"id" format:"uuid"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty" doc:"Absent if it was never used to sign in."`
}

func toPasskey(p identity.Passkey) passkey {
	out := passkey{ID: p.ID.String(), Name: p.Name, CreatedAt: time.UnixMilli(p.CreatedAt).UTC()}
	if p.LastUsedAt != 0 {
		t := time.UnixMilli(p.LastUsedAt).UTC()
		out.LastUsedAt = &t
	}
	return out
}

// webauthnOptions are a ceremony's options, the JSON that
// PublicKeyCredential.parseCreationOptionsFromJSON and
// parseRequestOptionsFromJSON take, under publicKey.
type webauthnOptions struct {
	Body map[string]any
}

type addPasskeyInput struct {
	Body struct {
		Name       string         `json:"name" minLength:"1" maxLength:"64"`
		Credential map[string]any `json:"credential" doc:"The new PublicKeyCredential, as its toJSON() gives it."`
	}
}

type passkeyOutput struct {
	Body passkey
}

type renamePasskeyInput struct {
	ID   string `path:"id" format:"uuid"`
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"64"`
	}
}

type passkeySignInInput struct {
	Body struct {
		Credential map[string]any `json:"credential" doc:"The PublicKeyCredential the browser got, as its toJSON() gives it."`
	}
}

type idPath struct {
	ID string `path:"id" format:"uuid"`
}

// options returns a ceremony's options, keeping its session data for the
// ceremony's end.
func options(ctx context.Context, s Services, opts any, data *webauthn.SessionData) (*webauthnOptions, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, err //nolint:wrapcheck // logged by the caller
	}
	s.Sessions.Put(ctx, sessionPasskey, string(b))
	var body map[string]any
	if b, err = json.Marshal(opts); err == nil {
		err = json.Unmarshal(b, &body)
	}
	return &webauthnOptions{Body: body}, err //nolint:wrapcheck // logged by the caller
}

// ceremony pops the session data options kept, and re-encodes the browser's
// credential for the library to parse.
func ceremony(ctx context.Context, s Services, cred map[string]any) (webauthn.SessionData, []byte, bool) {
	var data webauthn.SessionData
	raw := s.Sessions.PopString(ctx, sessionPasskey)
	if raw == "" || json.Unmarshal([]byte(raw), &data) != nil {
		return data, nil, false
	}
	b, err := json.Marshal(cred)
	return data, b, err == nil
}

func registerPasskeys(api huma.API, s Services, h authHelpers) {
	enabled := func() error {
		if err := h.serverOnly(); err != nil {
			return err
		}
		if s.Passkeys == nil {
			return huma.Error404NotFound("passkeys are not set up: set server.publicURL or auth.passkeys.rpID")
		}
		return nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "passkeyCreationOptions",
		Method:      http.MethodPost,
		Path:        "/api/v1/session/passkeys/options",
		Summary:     "Start adding a passkey",
		Description: "Returns the options to create a passkey for the signed-in user with, which must verify the user. Needs a recent sign-in.",
		Tags:        []string{"Session"},
		Errors:      []int{http.StatusForbidden, http.StatusNotFound},
		Metadata:    allowSession(),
	}, func(ctx context.Context, _ *struct{}) (*webauthnOptions, error) {
		if err := enabled(); err != nil {
			return nil, err
		}
		if err := h.recent(ctx); err != nil {
			return nil, err
		}
		pu, err := s.passkeyUser(ctx, actor(ctx))
		if err != nil {
			return nil, h.internal(ctx, "read passkeys", err)
		}
		exclude := make([]protocol.CredentialDescriptor, len(pu.creds))
		for i, c := range pu.creds {
			exclude[i] = c.Descriptor()
		}
		opts, data, err := s.Passkeys.BeginRegistration(pu,
			webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
				ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(), UserVerification: protocol.VerificationRequired,
			}),
			webauthn.WithExclusions(exclude))
		if err != nil {
			return nil, h.internal(ctx, "start adding a passkey", err)
		}
		out, err := options(ctx, s, opts.Response, data)
		if err != nil {
			return nil, h.internal(ctx, "start adding a passkey", err)
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "addPasskey",
		Method:        http.MethodPost,
		Path:          "/api/v1/session/passkeys",
		Summary:       "Add a passkey",
		Description:   "Stores the passkey made with the options from passkeyCreationOptions, under a name. Needs a recent sign-in.",
		Tags:          []string{"Session"},
		DefaultStatus: http.StatusCreated,
		Errors:        []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
		Metadata:      allowSession(),
	}, func(ctx context.Context, in *addPasskeyInput) (*passkeyOutput, error) {
		if err := enabled(); err != nil {
			return nil, err
		}
		if err := h.recent(ctx); err != nil {
			return nil, err
		}
		u := actor(ctx)
		data, body, ok := ceremony(ctx, s, in.Body.Credential)
		if !ok {
			return nil, huma.Error400BadRequest("start adding a passkey first")
		}
		parsed, err := protocol.ParseCredentialCreationResponseBytes(body)
		if err != nil {
			return nil, huma.Error400BadRequest("the credential is not valid")
		}
		pu, err := s.passkeyUser(ctx, u)
		if err != nil {
			return nil, h.internal(ctx, "read passkeys", err)
		}
		cred, err := s.Passkeys.CreateCredential(pu, data, parsed)
		if err != nil {
			s.record(ctx, audit.Entry{Action: audit.PasskeyAdd, Target: "user:" + u.ID.String(), Outcome: audit.Failure, Detail: map[string]string{"reason": "the credential did not verify"}})
			return nil, huma.Error400BadRequest("the credential did not verify")
		}
		stored, err := json.Marshal(cred)
		if err != nil {
			return nil, h.internal(ctx, "add a passkey", err)
		}
		p, err := s.Identity.AddPasskey(ctx, u, cred.ID, stored, cred.Authenticator.SignCount, in.Body.Name)
		if err != nil {
			return nil, identityError(ctx, s, "add a passkey", err)
		}
		s.record(ctx, audit.Entry{Action: audit.PasskeyAdd, Target: "user:" + u.ID.String(), Outcome: audit.Success, Detail: map[string]string{"passkey": p.ID.String(), "name": p.Name}})
		return &passkeyOutput{Body: toPasskey(p)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "renamePasskey",
		Method:        http.MethodPatch,
		Path:          "/api/v1/session/passkeys/{id}",
		Summary:       "Rename a passkey",
		Tags:          []string{"Session"},
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusNotFound, http.StatusUnprocessableEntity},
		Metadata:      allowSession(),
	}, func(ctx context.Context, in *renamePasskeyInput) (*struct{}, error) {
		if err := enabled(); err != nil {
			return nil, err
		}
		pid, err := id.Parse(in.ID)
		if err != nil {
			return nil, huma.Error404NotFound("no passkey " + in.ID)
		}
		if err := s.Identity.RenamePasskey(ctx, actor(ctx), pid, in.Body.Name); err != nil {
			return nil, identityError(ctx, s, "rename a passkey", err)
		}
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "removePasskey",
		Method:        http.MethodDelete,
		Path:          "/api/v1/session/passkeys/{id}",
		Summary:       "Remove a passkey",
		Description:   "Revokes one of the signed-in user's passkeys at once. Needs a recent sign-in.",
		Tags:          []string{"Session"},
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusForbidden, http.StatusNotFound},
		Metadata:      allowSession(),
	}, func(ctx context.Context, in *idPath) (*struct{}, error) {
		if err := enabled(); err != nil {
			return nil, err
		}
		if err := h.recent(ctx); err != nil {
			return nil, err
		}
		pid, err := id.Parse(in.ID)
		if err != nil {
			return nil, huma.Error404NotFound("no passkey " + in.ID)
		}
		if err := s.Identity.RemovePasskey(ctx, actor(ctx), pid); err != nil {
			return nil, identityError(ctx, s, "remove a passkey", err)
		}
		s.record(ctx, audit.Entry{Action: audit.PasskeyRemove, Target: "user:" + actor(ctx).ID.String(), Outcome: audit.Success, Detail: map[string]string{"passkey": in.ID}})
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "passkeyRequestOptions",
		Method:      http.MethodPost,
		Path:        "/api/v1/session/passkey/options",
		Summary:     "Start signing in with a passkey",
		Description: "Returns the options to sign in with any passkey of this server with, which must verify the user.",
		Tags:        []string{"Session"},
		Errors:      []int{http.StatusNotFound, http.StatusTooManyRequests},
		Metadata:    allow(public),
	}, func(ctx context.Context, _ *struct{}) (*webauthnOptions, error) {
		if err := enabled(); err != nil {
			return nil, err
		}
		if err := h.limited(ctx); err != nil {
			return nil, err
		}
		opts, data, err := s.Passkeys.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
		if err != nil {
			return nil, h.internal(ctx, "start a passkey sign-in", err)
		}
		out, err := options(ctx, s, opts.Response, data)
		if err != nil {
			return nil, h.internal(ctx, "start a passkey sign-in", err)
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "signInWithPasskey",
		Method:      http.MethodPost,
		Path:        "/api/v1/session/passkey",
		Summary:     "Sign in with a passkey",
		Description: "Signs in, in a new session, with the passkey the browser got with the options from passkeyRequestOptions. " +
			"A passkey verifies its user, so it needs no second factor. A passkey whose signature counter went back, as a cloned one's does, is refused.",
		Tags:     []string{"Session"},
		Errors:   []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusNotFound, http.StatusTooManyRequests},
		Metadata: allow(public),
	}, func(ctx context.Context, in *passkeySignInInput) (*userOutput, error) {
		if err := enabled(); err != nil {
			return nil, err
		}
		if err := h.limited(ctx); err != nil {
			return nil, err
		}
		data, body, ok := ceremony(ctx, s, in.Body.Credential)
		if !ok {
			return nil, huma.Error400BadRequest("start signing in with a passkey first")
		}
		parsed, err := protocol.ParseCredentialRequestResponseBytes(body)
		if err != nil {
			return nil, huma.Error400BadRequest("the credential is not valid")
		}
		fail := func(reason string, target string) error {
			s.record(ctx, audit.Entry{Action: audit.SignIn, Target: target, Outcome: audit.Failure, Detail: map[string]string{"method": "passkey", "reason": reason}})
			return huma.Error401Unauthorized("the passkey is not valid here")
		}
		var u identity.User
		var p identity.Passkey
		lookup := func(rawID, userHandle []byte) (webauthn.User, error) {
			var err error
			if u, p, err = s.Identity.PasskeyUser(ctx, rawID); err != nil {
				return nil, err //nolint:wrapcheck // the library wraps it
			}
			if !bytes.Equal(userHandle, u.ID[:]) {
				return nil, errors.New("the user handle is not the passkey's user's")
			}
			pu, err := s.passkeyUser(ctx, u)
			return pu, err
		}
		_, cred, err := s.Passkeys.ValidatePasskeyLogin(lookup, data, parsed)
		if err != nil {
			target := ""
			if u.ID != (id.ID{}) {
				target = "user:" + u.ID.String()
			}
			return nil, fail("the passkey did not verify", target)
		}
		stored, err := json.Marshal(cred)
		if err != nil {
			return nil, h.internal(ctx, "sign in with a passkey", err)
		}
		err = s.Identity.UsePasskey(ctx, p, parsed.Response.AuthenticatorData.Counter, stored)
		if errors.Is(err, identity.ErrPasskeyCloned) {
			s.Log.WarnContext(ctx, "a passkey's signature counter went back, as a cloned one's does", "user", u.ID.String(), "passkey", p.ID.String())
			return nil, fail("the passkey's signature counter went back", "user:"+u.ID.String())
		}
		if err != nil {
			return nil, h.internal(ctx, "sign in with a passkey", err)
		}
		if err := h.signIn(ctx, u); err != nil {
			return nil, h.internal(ctx, "start a session", err)
		}
		s.record(ctx, audit.Entry{Actor: u.ID, Action: audit.SignIn, Target: "user:" + u.ID.String(), Outcome: audit.Success, Detail: map[string]string{"method": "passkey", "passkey": p.ID.String()}})
		return &userOutput{ETag: etag(u.Version), Body: toUser(u)}, nil
	})
}
