// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

type token struct {
	ID         string     `json:"id" format:"uuid"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes" doc:"read, write, alerts and admin, in that order."`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty" doc:"Absent for a token that never expires."`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty" doc:"To the minute; absent for a token never used."`
}

func toToken(t identity.Token) token {
	out := token{ID: t.ID.String(), Name: t.Name, CreatedAt: time.UnixMilli(t.CreatedAt).UTC()}
	for _, sc := range t.Scopes {
		out.Scopes = append(out.Scopes, string(sc))
	}
	if t.ExpiresAt != 0 {
		at := time.UnixMilli(t.ExpiresAt).UTC()
		out.ExpiresAt = &at
	}
	if t.LastUsed != 0 {
		at := time.UnixMilli(t.LastUsed).UTC()
		out.LastUsedAt = &at
	}
	return out
}

type tokensOutput struct {
	Body struct {
		Items []token `json:"items" doc:"Newest first."`
	}
}

type createTokenInput struct {
	Body struct {
		Name      string     `json:"name" minLength:"1" maxLength:"80"`
		Scopes    []string   `json:"scopes" minItems:"1" uniqueItems:"true" doc:"admin only for an admin."`
		ExpiresAt *time.Time `json:"expiresAt,omitempty" doc:"Absent for a token that never expires."`
	}
}

type createTokenOutput struct {
	Body struct {
		Token  token  `json:"token"`
		Secret string `json:"secret" doc:"The token to send as Authorization: Bearer. It is shown only here, once."`
	}
}

func registerTokens(api huma.API, s Services) {
	serverOnly := func() error {
		if s.Sessions == nil {
			return huma.Error404NotFound("personal mode has no accounts")
		}
		return nil
	}
	huma.Register(api, huma.Operation{
		OperationID: "listTokens",
		Method:      http.MethodGet,
		Path:        "/api/v1/tokens",
		Summary:     "List your API tokens",
		Description: "Returns the signed-in user's API tokens that are not revoked, newest first, without their secrets.",
		Tags:        []string{"Tokens"},
		Errors:      []int{http.StatusNotFound},
		Metadata:    allowSession(),
	}, func(ctx context.Context, _ *struct{}) (*tokensOutput, error) {
		if err := serverOnly(); err != nil {
			return nil, err
		}
		ts, err := s.Identity.Tokens(ctx, actor(ctx))
		if err != nil {
			return nil, identityError(ctx, s, "list tokens", err)
		}
		out := &tokensOutput{}
		out.Body.Items = make([]token, len(ts))
		for i, t := range ts {
			out.Body.Items[i] = toToken(t)
		}
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "createToken",
		Method:      http.MethodPost,
		Path:        "/api/v1/tokens",
		Summary:     "Make an API token",
		Description: "Makes an API token with scopes for the signed-in user and returns its secret, which is never shown again. " +
			"Programs send it as Authorization: Bearer wf_…; it may call what its scopes allow and the user may do, but not manage tokens.",
		Tags:          []string{"Tokens"},
		DefaultStatus: http.StatusCreated,
		Errors:        []int{http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity},
		Metadata:      allowSession(),
	}, func(ctx context.Context, in *createTokenInput) (*createTokenOutput, error) {
		if err := serverOnly(); err != nil {
			return nil, err
		}
		scopes := make([]identity.Scope, len(in.Body.Scopes))
		for i, sc := range in.Body.Scopes {
			scopes[i] = identity.Scope(sc)
		}
		var expires int64
		if in.Body.ExpiresAt != nil {
			expires = in.Body.ExpiresAt.UnixMilli()
		}
		t, secret, err := s.Identity.CreateToken(ctx, actor(ctx), in.Body.Name, scopes, expires)
		if err != nil {
			return nil, identityError(ctx, s, "create token", err)
		}
		s.record(ctx, audit.Entry{
			Action: audit.TokenCreate, Target: "token:" + t.ID.String(), Outcome: audit.Success,
			Detail: map[string]string{"name": t.Name, "scopes": strings.Join(toToken(t).Scopes, ",")},
		})
		out := &createTokenOutput{}
		out.Body.Token, out.Body.Secret = toToken(t), secret
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID:   "revokeToken",
		Method:        http.MethodDelete,
		Path:          "/api/v1/tokens/{id}",
		Summary:       "Revoke an API token",
		Description:   "Revokes one of the signed-in user's API tokens at once.",
		Tags:          []string{"Tokens"},
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusNotFound},
		Metadata:      allowSession(),
	}, func(ctx context.Context, in *struct {
		ID string `path:"id" format:"uuid"`
	},
	) (*struct{}, error) {
		if err := serverOnly(); err != nil {
			return nil, err
		}
		tid, err := id.Parse(in.ID)
		if err != nil {
			return nil, huma.Error404NotFound("no token " + in.ID)
		}
		err = s.Identity.RevokeToken(ctx, actor(ctx), tid)
		if errors.Is(err, identity.ErrNotFound) {
			return nil, huma.Error404NotFound("no token " + in.ID)
		}
		if err != nil {
			return nil, identityError(ctx, s, "revoke token", err)
		}
		s.record(ctx, audit.Entry{Action: audit.TokenRevoke, Target: "token:" + tid.String(), Outcome: audit.Success})
		return &struct{}{}, nil
	})
}
