// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// ShareStore stores users and what they share.
type ShareStore interface {
	workspace.Repository
	identity.Repository
}

// TestShares runs the workspace.ShareRepository contract. newRepo must return
// an empty, migrated store each time it is called.
func TestShares(t *testing.T, newRepo func(t *testing.T) ShareStore) {
	setUp := func(t *testing.T) (ShareStore, map[string]id.ID, workspace.Layout, workspace.Watchlist) {
		t.Helper()
		repo := newRepo(t)
		users := map[string]id.ID{}
		for i, name := range []string{"ann", "bob", "cy"} {
			u := identity.User{ID: id.New(time.UnixMilli(T0 + int64(i))), Username: name, Role: identity.RoleMember, Status: identity.StatusActive, Epoch: 1, Version: 1}
			if err := repo.CreateUser(t.Context(), u, "h"); err != nil {
				t.Fatal(err)
			}
			users[name] = u.ID
		}
		l := workspace.Layout{
			ID: id.New(time.UnixMilli(T0)), Name: "Majors", Doc: []byte(`{"panes":[]}`), SchemaVersion: 1, Default: true, Version: 1, CreatedAt: T0, UpdatedAt: T0 + 5,
		}
		if err := repo.CreateLayout(t.Context(), users["ann"], l, nil); err != nil {
			t.Fatal(err)
		}
		w := workspace.Watchlist{ID: id.New(time.UnixMilli(T0 + 1)), Name: "crypto", Sections: []workspace.Section{{Items: []string{"binance:BTCUSDT"}}}, Version: 1, CreatedAt: T0, UpdatedAt: T0 + 6}
		if err := repo.CreateWatchlist(t.Context(), users["ann"], w); err != nil {
			t.Fatal(err)
		}
		return repo, users, l, w
	}

	t.Run("access is the owner's, a share's, or none", func(t *testing.T) {
		repo, users, l, w := setUp(t)
		ctx := t.Context()
		for _, c := range []struct {
			kind workspace.Kind
			res  id.ID
		}{{workspace.KindLayout, l.ID}, {workspace.KindWatchlist, w.ID}} {
			if owner, a, err := repo.Access(ctx, c.kind, c.res, users["ann"]); err != nil || owner != users["ann"] || a != workspace.AccessOwner {
				t.Errorf("%s: ann's access = %v %q %v, want hers as owner", c.kind, owner, a, err)
			}
			if _, _, err := repo.Access(ctx, c.kind, c.res, users["bob"]); !errors.Is(err, workspace.ErrNotFound) {
				t.Errorf("%s: bob's access before a share = %v, want ErrNotFound", c.kind, err)
			}
			if _, _, err := repo.Access(ctx, c.kind, id.New(time.UnixMilli(T0+9)), users["ann"]); !errors.Is(err, workspace.ErrNotFound) {
				t.Errorf("%s: access to none = %v, want ErrNotFound", c.kind, err)
			}
			for _, a := range []workspace.Access{workspace.AccessRead, workspace.AccessEdit} {
				if err := repo.PutShare(ctx, workspace.Share{Kind: c.kind, Resource: c.res, User: users["bob"], Access: a, CreatedAt: T0}); err != nil {
					t.Fatal(err)
				}
				if owner, got, err := repo.Access(ctx, c.kind, c.res, users["bob"]); err != nil || owner != users["ann"] || got != a {
					t.Errorf("%s: bob's access after sharing it %s = %v %q %v", c.kind, a, owner, got, err)
				}
			}
			if _, _, err := repo.Access(ctx, c.kind, c.res, users["cy"]); !errors.Is(err, workspace.ErrNotFound) {
				t.Errorf("%s: cy's access = %v, want ErrNotFound", c.kind, err)
			}
			if err := repo.DeleteShare(ctx, c.kind, c.res, users["bob"]); err != nil {
				t.Fatal(err)
			}
			if err := repo.DeleteShare(ctx, c.kind, c.res, users["bob"]); !errors.Is(err, workspace.ErrNotFound) {
				t.Errorf("%s: deleting the share again = %v, want ErrNotFound", c.kind, err)
			}
			if _, _, err := repo.Access(ctx, c.kind, c.res, users["bob"]); !errors.Is(err, workspace.ErrNotFound) {
				t.Errorf("%s: bob's access after the share is deleted = %v, want ErrNotFound", c.kind, err)
			}
		}
	})

	t.Run("shares are listed by username and what is shared by name", func(t *testing.T) {
		repo, users, l, w := setUp(t)
		ctx := t.Context()
		put := func(kind workspace.Kind, res id.ID, user string, a workspace.Access) {
			t.Helper()
			if err := repo.PutShare(ctx, workspace.Share{Kind: kind, Resource: res, User: users[user], Access: a, CreatedAt: T0 + 1}); err != nil {
				t.Fatal(err)
			}
		}
		put(workspace.KindLayout, l.ID, "cy", workspace.AccessEdit)
		put(workspace.KindLayout, l.ID, "bob", workspace.AccessRead)
		put(workspace.KindWatchlist, w.ID, "bob", workspace.AccessEdit)
		got, err := repo.Shares(ctx, workspace.KindLayout, l.ID)
		want := []workspace.Share{
			{Kind: workspace.KindLayout, Resource: l.ID, User: users["bob"], Username: "bob", Access: workspace.AccessRead, CreatedAt: T0 + 1},
			{Kind: workspace.KindLayout, Resource: l.ID, User: users["cy"], Username: "cy", Access: workspace.AccessEdit, CreatedAt: T0 + 1},
		}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("Shares = %v, diff (-want +got):\n%s", err, diff)
		}
		shared, err := repo.SharedWith(ctx, users["bob"])
		wantShared := []workspace.Shared{
			{Kind: workspace.KindWatchlist, Resource: w.ID, Name: "crypto", Owner: users["ann"], OwnerName: "ann", Access: workspace.AccessEdit, UpdatedAt: T0 + 6},
			{Kind: workspace.KindLayout, Resource: l.ID, Name: "Majors", Owner: users["ann"], OwnerName: "ann", Access: workspace.AccessRead, UpdatedAt: T0 + 5},
		}
		if diff := cmp.Diff(wantShared, shared); err != nil || diff != "" {
			t.Errorf("SharedWith = %v, diff (-want +got):\n%s", err, diff)
		}
		if shared, err := repo.SharedWith(ctx, users["ann"]); err != nil || len(shared) != 0 {
			t.Errorf("SharedWith the owner = %+v, %v, want none", shared, err)
		}
	})

	t.Run("deleting a layout or watchlist deletes its shares", func(t *testing.T) {
		repo, users, l, w := setUp(t)
		ctx := t.Context()
		other := workspace.Layout{ID: id.New(time.UnixMilli(T0 + 2)), Name: "Other", Doc: []byte(`{"panes":[]}`), SchemaVersion: 1, Version: 1, CreatedAt: T0, UpdatedAt: T0}
		if err := repo.CreateLayout(ctx, users["ann"], other, nil); err != nil {
			t.Fatal(err)
		}
		for _, sh := range []workspace.Share{
			{Kind: workspace.KindLayout, Resource: l.ID, User: users["bob"], Access: workspace.AccessRead},
			{Kind: workspace.KindWatchlist, Resource: w.ID, User: users["bob"], Access: workspace.AccessRead},
		} {
			if err := repo.PutShare(ctx, sh); err != nil {
				t.Fatal(err)
			}
		}
		if err := repo.DeleteLayout(ctx, users["ann"], l.ID); err != nil {
			t.Fatal(err)
		}
		if err := repo.DeleteWatchlist(ctx, users["ann"], w.ID); err != nil {
			t.Fatal(err)
		}
		if shared, err := repo.SharedWith(ctx, users["bob"]); err != nil || len(shared) != 0 {
			t.Errorf("SharedWith after the deletes = %+v, %v, want none", shared, err)
		}
	})
}
