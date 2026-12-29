// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

type share struct {
	UserID    string    `json:"userId" format:"uuid"`
	Username  string    `json:"username"`
	Access    string    `json:"access" enum:"read,edit"`
	CreatedAt time.Time `json:"createdAt"`
}

type shareList struct {
	Items []share `json:"items" doc:"By username."`
}

type sharesInput struct {
	ID string `path:"id" format:"uuid"`
}

type putShareInput struct {
	ID   string `path:"id" format:"uuid"`
	Body struct {
		Username string `json:"username" minLength:"1" maxLength:"64" doc:"The user to share it with, who must be active."`
		Access   string `json:"access" enum:"read,edit" doc:"read lets them see it; edit also lets them change it, but not share or delete it."`
	}
}

type deleteShareInput struct {
	ID   string `path:"id" format:"uuid"`
	User string `path:"user" format:"uuid"`
}

type sharedItem struct {
	Kind      string    `json:"kind" enum:"layout,watchlist"`
	ID        string    `json:"id" format:"uuid"`
	Name      string    `json:"name"`
	Owner     string    `json:"owner" doc:"The owner's username."`
	Access    string    `json:"access" enum:"read,edit"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type sharedList struct {
	Items []sharedItem `json:"items" doc:"By name."`
}

func registerShares(api huma.API, s Services) {
	huma.Register(api, huma.Operation{
		OperationID: "listShared",
		Metadata:    allow(member),
		Method:      http.MethodGet,
		Path:        "/api/v1/shared",
		Summary:     "Shared with me",
		Description: "Returns the layouts and watchlists other users share with the caller.",
		Tags:        []string{"Sharing"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body sharedList }, error) {
		sh, err := s.Workspace.SharedWith(ctx, owner(ctx))
		if err != nil {
			s.Log.ErrorContext(ctx, "list what is shared", logx.KeyErr, err)
			return nil, huma.Error500InternalServerError("")
		}
		out := sharedList{Items: make([]sharedItem, len(sh))}
		for i, x := range sh {
			out.Items[i] = sharedItem{
				Kind: string(x.Kind), ID: x.Resource.String(), Name: x.Name, Owner: x.OwnerName, Access: string(x.Access),
				UpdatedAt: time.UnixMilli(x.UpdatedAt).UTC(),
			}
		}
		return &struct{ Body sharedList }{out}, nil
	})
	for _, k := range []struct {
		kind         workspace.Kind
		path, tag, n string
	}{
		{workspace.KindLayout, "/api/v1/layouts/{id}/shares", "Layouts", "Layout"},
		{workspace.KindWatchlist, "/api/v1/watchlists/{id}/shares", "Watchlists", "Watchlist"},
	} {
		noun := string(k.kind)
		fail := func(ctx context.Context, err error, raw string) error {
			var invalid *workspace.ValidationError
			switch {
			case errors.As(err, &invalid):
				return invalidField(invalid.Field, invalid.Message, nil)
			case errors.Is(err, workspace.ErrNotFound):
				return huma.Error404NotFound("no " + noun + " " + raw)
			case errors.Is(err, workspace.ErrForbidden):
				return huma.Error403Forbidden("only its owner shares a " + noun)
			}
			s.Log.ErrorContext(ctx, "share a "+noun, logx.KeyErr, err)
			return huma.Error500InternalServerError("")
		}
		huma.Register(api, huma.Operation{
			OperationID: "list" + k.n + "Shares",
			Metadata:    allow(member),
			Method:      http.MethodGet,
			Path:        k.path,
			Summary:     "Who a " + noun + " is shared with",
			Description: "Only its owner sees who a " + noun + " is shared with.",
			Tags:        []string{k.tag, "Sharing"},
			Errors:      []int{http.StatusForbidden, http.StatusNotFound},
		}, func(ctx context.Context, in *sharesInput) (*struct{ Body shareList }, error) {
			rid, err := id.Parse(in.ID)
			if err != nil {
				return nil, huma.Error404NotFound("no " + noun + " " + in.ID)
			}
			sh, err := s.Workspace.Shares(ctx, k.kind, rid, owner(ctx))
			if err != nil {
				return nil, fail(ctx, err, in.ID)
			}
			out := shareList{Items: make([]share, len(sh))}
			for i, x := range sh {
				out.Items[i] = toShare(x)
			}
			return &struct{ Body shareList }{out}, nil
		})
		huma.Register(api, huma.Operation{
			OperationID: "share" + k.n,
			Metadata:    allow(member),
			Method:      http.MethodPost,
			Path:        k.path,
			Summary:     "Share a " + noun,
			Description: "Shares a " + noun + " with a user, or changes what they may do with it. Only its owner shares it, and only in server mode. " +
				"A user it is shared with sees it under GET /shared.",
			Tags:   []string{k.tag, "Sharing"},
			Errors: []int{http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity},
		}, func(ctx context.Context, in *putShareInput) (*struct{ Body share }, error) {
			rid, err := id.Parse(in.ID)
			if err != nil {
				return nil, huma.Error404NotFound("no " + noun + " " + in.ID)
			}
			if s.Sessions == nil {
				return nil, huma.Error403Forbidden("personal mode has no other users to share with")
			}
			// Checked first, so only the owner learns which usernames exist.
			if a, err := s.Workspace.AccessOf(ctx, k.kind, rid, owner(ctx)); err != nil || a != workspace.AccessOwner {
				return nil, fail(ctx, cmp.Or(err, workspace.ErrForbidden), in.ID)
			}
			u, err := s.Identity.ActiveUser(ctx, in.Body.Username)
			if errors.Is(err, identity.ErrNotFound) {
				return nil, invalidField("body.username", "is no active user", in.Body.Username)
			}
			if err != nil {
				return nil, fail(ctx, err, in.ID)
			}
			sh, err := s.Workspace.Share(ctx, k.kind, rid, owner(ctx), u.ID, workspace.Access(in.Body.Access))
			if err != nil {
				return nil, fail(ctx, err, in.ID)
			}
			s.record(ctx, audit.Entry{
				Action: audit.Share, Target: noun + ":" + rid.String(), Outcome: audit.Success,
				Detail: map[string]string{"user": u.ID.String(), "access": in.Body.Access},
			})
			sh.Username = u.Username
			return &struct{ Body share }{toShare(sh)}, nil
		})
		huma.Register(api, huma.Operation{
			OperationID:   "unshare" + k.n,
			Metadata:      allow(member),
			Method:        http.MethodDelete,
			Path:          k.path + "/{user}",
			Summary:       "Stop sharing a " + noun,
			Description:   "Ends a user's access to a " + noun + " at once, also on a WebSocket showing it. Only its owner does it.",
			Tags:          []string{k.tag, "Sharing"},
			DefaultStatus: http.StatusNoContent,
			Errors:        []int{http.StatusForbidden, http.StatusNotFound},
		}, func(ctx context.Context, in *deleteShareInput) (*struct{}, error) {
			rid, err := id.Parse(in.ID)
			if err != nil {
				return nil, huma.Error404NotFound("no " + noun + " " + in.ID)
			}
			uid, err := id.Parse(in.User)
			if err != nil {
				return nil, huma.Error404NotFound("no share with " + in.User)
			}
			if err := s.Workspace.Unshare(ctx, k.kind, rid, owner(ctx), uid); err != nil {
				return nil, fail(ctx, err, in.ID)
			}
			s.record(ctx, audit.Entry{
				Action: audit.Unshare, Target: noun + ":" + rid.String(), Outcome: audit.Success,
				Detail: map[string]string{"user": uid.String()},
			})
			return &struct{}{}, nil
		})
	}
}

func toShare(x workspace.Share) share {
	return share{UserID: x.User.String(), Username: x.Username, Access: string(x.Access), CreatedAt: time.UnixMilli(x.CreatedAt).UTC()}
}
