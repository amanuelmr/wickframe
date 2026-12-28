// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/identity"
)

// recentAuth is how long after signing in, or confirming who they are, a
// user may change how they sign in.
const recentAuth = 5 * time.Minute

// Code attempts allowed per user and window, on top of the per-client limit:
// 3 codes are accepted at a time, of a million.
const (
	codeAttempts       = 5
	codeAttemptsWindow = 5 * time.Minute
)

// authHelpers are what the operations that sign in or change how a user signs
// in share.
type authHelpers struct {
	limited    func(ctx context.Context) error
	serverOnly func() error
	signIn     func(ctx context.Context, u identity.User) error
	internal   func(ctx context.Context, what string, err error) error
	// recent refuses a change to how the user signs in if they did not sign
	// in or confirm who they are in the last recentAuth.
	recent func(ctx context.Context) error
	// code checks a code from the user's authenticator app, or a recovery
	// code, limited per user.
	code func(ctx context.Context, u identity.User, code string) error
}

// recentUntil returns until when the session's user may change how they sign
// in without confirming who they are.
func (s Services) recentUntil(ctx context.Context) time.Time {
	return time.UnixMilli(s.Sessions.GetInt64(ctx, sessionAuthAt)).Add(recentAuth).UTC()
}

func (s Services) checkCode(ctx context.Context, codes *limiter, u identity.User, code string) error {
	if wait := codes.take(u.ID.String()); wait > 0 {
		return tooMany(wait)
	}
	var err error
	if strings.ContainsRune(code, '-') || len(code) > 8 {
		err = s.Identity.UseRecoveryCode(ctx, u.ID, code)
	} else {
		err = s.Identity.VerifyTOTP(ctx, u.ID, code)
	}
	if errors.Is(err, identity.ErrBadCode) || errors.Is(err, identity.ErrTOTPDisabled) {
		return huma.Error401Unauthorized(identity.ErrBadCode.Error())
	}
	return err
}

func tooMany(wait time.Duration) error {
	p, _ := huma.NewError(http.StatusTooManyRequests, "too many attempts; try again in "+strconv.Itoa(int(wait.Seconds())+1)+" s").(*Problem)
	return p
}

type securityOutput struct {
	Body struct {
		TOTP              bool       `json:"totp" doc:"Whether a code from an authenticator app is asked for after the password."`
		RecoveryCodesLeft int        `json:"recoveryCodesLeft"`
		Passkeys          []passkey  `json:"passkeys" doc:"Oldest first."`
		Identities        []oidcLink `json:"identities" doc:"The single sign-on identities linked to the user, oldest first."`
		RecentUntil       *time.Time `json:"recentUntil,omitempty" doc:"Until when the user may change how they sign in without confirming who they are; absent if they must now."`
	}
}

type oidcLink struct {
	ID        string    `json:"id" format:"uuid"`
	Issuer    string    `json:"issuer"`
	Email     string    `json:"email,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type reauthInput struct {
	Body struct {
		Password string `json:"password,omitempty" maxLength:"128"`
		Code     string `json:"code,omitempty" maxLength:"32" doc:"A code from the user's authenticator app, in place of the password."`
	}
}

type totpSetupOutput struct {
	Body struct {
		Secret string `json:"secret" doc:"The base32 secret, to type into an authenticator app."`
		URI    string `json:"uri" doc:"The otpauth:// URI of the secret, for a QR code."`
	}
}

type codeInput struct {
	Body struct {
		Code string `json:"code" minLength:"6" maxLength:"8" doc:"A code from the authenticator app."`
	}
}

type recoveryCodesOutput struct {
	Body struct {
		Codes []string `json:"codes" doc:"Each signs in once in place of a code from the authenticator app; they are not shown again."`
	}
}

func registerSecurity(api huma.API, s Services, h authHelpers) {
	huma.Register(api, huma.Operation{
		OperationID: "getSecurity",
		Method:      http.MethodGet,
		Path:        "/api/v1/session/security",
		Summary:     "Get how you sign in",
		Description: "Returns the signed-in user's second factor, passkeys and single sign-on identities.",
		Tags:        []string{"Session"},
		Errors:      []int{http.StatusNotFound},
		Metadata:    allowSession(),
	}, func(ctx context.Context, _ *struct{}) (*securityOutput, error) {
		if err := h.serverOnly(); err != nil {
			return nil, err
		}
		u := actor(ctx)
		out := &securityOutput{}
		var err error
		if out.Body.TOTP, out.Body.RecoveryCodesLeft, err = s.Identity.TOTPState(ctx, u.ID); err != nil {
			return nil, h.internal(ctx, "read second factor", err)
		}
		ps, err := s.Identity.Passkeys(ctx, u)
		if err != nil {
			return nil, h.internal(ctx, "read passkeys", err)
		}
		out.Body.Passkeys = make([]passkey, len(ps))
		for i, p := range ps {
			out.Body.Passkeys[i] = toPasskey(p)
		}
		ids, err := s.Identity.OIDCIdentities(ctx, u)
		if err != nil {
			return nil, h.internal(ctx, "read identities", err)
		}
		out.Body.Identities = make([]oidcLink, len(ids))
		for i, oi := range ids {
			out.Body.Identities[i] = oidcLink{ID: oi.ID.String(), Issuer: oi.Issuer, Email: oi.Email, CreatedAt: time.UnixMilli(oi.CreatedAt).UTC()}
		}
		if until := s.recentUntil(ctx); until.After(s.Clock.Now()) {
			out.Body.RecentUntil = &until
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "reauthenticate",
		Method:        http.MethodPost,
		Path:          "/api/v1/session/reauth",
		Summary:       "Confirm it is you",
		Description:   "Confirms the signed-in user with their password or a code from their authenticator app, in a new session, so they may change how they sign in for " + recentAuth.String() + ". Signing in again does too.",
		Tags:          []string{"Session"},
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusTooManyRequests},
		Metadata:      allowSession(),
	}, func(ctx context.Context, in *reauthInput) (*struct{}, error) {
		if err := h.serverOnly(); err != nil {
			return nil, err
		}
		if err := h.limited(ctx); err != nil {
			return nil, err
		}
		u := actor(ctx)
		target := "user:" + u.ID.String()
		var err error
		switch {
		case in.Body.Password != "":
			var got identity.User
			if got, err = s.Identity.Authenticate(ctx, u.Username, in.Body.Password); err == nil && got.ID != u.ID {
				err = identity.ErrBadCredentials
			}
			if errors.Is(err, identity.ErrBadCredentials) {
				err = huma.Error401Unauthorized(identity.ErrBadCredentials.Error())
			}
		case in.Body.Code != "":
			err = h.code(ctx, u, in.Body.Code)
		default:
			return nil, invalidField("body.password", "enter your password or a code from your authenticator app", nil)
		}
		var status huma.StatusError
		if errors.As(err, &status) {
			if status.GetStatus() == http.StatusUnauthorized {
				s.record(ctx, audit.Entry{Action: audit.Reauth, Target: target, Outcome: audit.Failure})
			}
			return nil, err
		}
		if err != nil {
			return nil, h.internal(ctx, "confirm the user", err)
		}
		if err := h.signIn(ctx, u); err != nil {
			return nil, h.internal(ctx, "renew the session", err)
		}
		s.record(ctx, audit.Entry{Action: audit.Reauth, Target: target, Outcome: audit.Success})
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "startTOTP",
		Method:      http.MethodPost,
		Path:        "/api/v1/session/totp/setup",
		Summary:     "Start setting up an authenticator app",
		Description: "Makes a new secret for an authenticator app (RFC 6238: 30 s, 6 digits, SHA-1). It is asked for after the password only once enableTOTP confirms a code from it. Needs a recent sign-in.",
		Tags:        []string{"Session"},
		Errors:      []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict},
		Metadata:    allowSession(),
	}, func(ctx context.Context, _ *struct{}) (*totpSetupOutput, error) {
		if err := h.serverOnly(); err != nil {
			return nil, err
		}
		if err := h.recent(ctx); err != nil {
			return nil, err
		}
		secret, uri, err := s.Identity.StartTOTP(ctx, actor(ctx))
		if err != nil {
			return nil, identityError(ctx, s, "start totp", err)
		}
		out := &totpSetupOutput{}
		out.Body.Secret, out.Body.URI = secret, uri
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "enableTOTP",
		Method:      http.MethodPost,
		Path:        "/api/v1/session/totp",
		Summary:     "Turn on the authenticator app",
		Description: "Confirms a code from the app set up with startTOTP, so a code is asked for after the password from now on, and returns " + strconv.Itoa(identity.RecoveryCodes) + " recovery codes. Needs a recent sign-in.",
		Tags:        []string{"Session"},
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests},
		Metadata:    allowSession(),
	}, func(ctx context.Context, in *codeInput) (*recoveryCodesOutput, error) {
		if err := h.serverOnly(); err != nil {
			return nil, err
		}
		if err := h.recent(ctx); err != nil {
			return nil, err
		}
		u := actor(ctx)
		codes, err := s.Identity.EnableTOTP(ctx, u, in.Body.Code)
		if errors.Is(err, identity.ErrBadCode) {
			s.record(ctx, audit.Entry{Action: audit.TOTPEnable, Target: "user:" + u.ID.String(), Outcome: audit.Failure, Detail: map[string]string{"reason": "wrong code"}})
			return nil, huma.Error401Unauthorized(err.Error())
		}
		if err != nil {
			return nil, identityError(ctx, s, "enable totp", err)
		}
		if err := s.Sessions.RenewToken(ctx); err != nil {
			return nil, h.internal(ctx, "renew the session", err)
		}
		s.record(ctx, audit.Entry{Action: audit.TOTPEnable, Target: "user:" + u.ID.String(), Outcome: audit.Success})
		out := &recoveryCodesOutput{}
		out.Body.Codes = codes
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "disableTOTP",
		Method:        http.MethodDelete,
		Path:          "/api/v1/session/totp",
		Summary:       "Turn off the authenticator app",
		Description:   "Stops asking for a code after the password, and deletes the recovery codes. Needs a recent sign-in.",
		Tags:          []string{"Session"},
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusForbidden, http.StatusNotFound},
		Metadata:      allowSession(),
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		if err := h.serverOnly(); err != nil {
			return nil, err
		}
		if err := h.recent(ctx); err != nil {
			return nil, err
		}
		u := actor(ctx)
		if err := s.Identity.DisableTOTP(ctx, u); err != nil {
			return nil, h.internal(ctx, "disable totp", err)
		}
		if err := s.Sessions.RenewToken(ctx); err != nil {
			return nil, h.internal(ctx, "renew the session", err)
		}
		s.record(ctx, audit.Entry{Action: audit.TOTPDisable, Target: "user:" + u.ID.String(), Outcome: audit.Success})
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "regenerateRecoveryCodes",
		Method:      http.MethodPost,
		Path:        "/api/v1/session/recovery-codes",
		Summary:     "Get new recovery codes",
		Description: "Replaces the signed-in user's recovery codes with " + strconv.Itoa(identity.RecoveryCodes) + " new ones. Needs a recent sign-in.",
		Tags:        []string{"Session"},
		Errors:      []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict},
		Metadata:    allowSession(),
	}, func(ctx context.Context, _ *struct{}) (*recoveryCodesOutput, error) {
		if err := h.serverOnly(); err != nil {
			return nil, err
		}
		if err := h.recent(ctx); err != nil {
			return nil, err
		}
		u := actor(ctx)
		codes, err := s.Identity.RegenerateRecoveryCodes(ctx, u)
		if err != nil {
			return nil, identityError(ctx, s, "regenerate recovery codes", err)
		}
		s.record(ctx, audit.Entry{Action: audit.RecoveryCodes, Target: "user:" + u.ID.String(), Outcome: audit.Success})
		out := &recoveryCodesOutput{}
		out.Body.Codes = codes
		return out, nil
	})
}
