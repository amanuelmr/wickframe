// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// Access implements workspace.ShareRepository.
func (s *Store) Access(ctx context.Context, kind workspace.Kind, resource, user id.ID) (id.ID, workspace.Access, error) {
	var r db.LayoutAccessRow
	var err error
	if kind == workspace.KindLayout {
		r, err = s.q.LayoutAccess(ctx, db.LayoutAccessParams{ID: uuid(resource), UserID: uuid(user)})
	} else {
		var w db.WatchlistAccessRow
		w, err = s.q.WatchlistAccess(ctx, db.WatchlistAccessParams{ID: uuid(resource), UserID: uuid(user)})
		r = db.LayoutAccessRow(w)
	}
	if err != nil {
		return id.ID{}, "", notFound(err)
	}
	owner := id.ID(r.OwnerID.Bytes)
	switch {
	case owner == user:
		return owner, workspace.AccessOwner, nil
	case r.Access != nil:
		return owner, workspace.Access(*r.Access), nil
	}
	return id.ID{}, "", workspace.ErrNotFound
}

// PutShare implements workspace.ShareRepository.
func (s *Store) PutShare(ctx context.Context, sh workspace.Share) error {
	if sh.Kind == workspace.KindLayout {
		return s.q.PutLayoutShare(ctx, db.PutLayoutShareParams{LayoutID: uuid(sh.Resource), UserID: uuid(sh.User), Access: string(sh.Access), CreatedAt: sh.CreatedAt})
	}
	return s.q.PutWatchlistShare(ctx, db.PutWatchlistShareParams{WatchlistID: uuid(sh.Resource), UserID: uuid(sh.User), Access: string(sh.Access), CreatedAt: sh.CreatedAt})
}

// DeleteShare implements workspace.ShareRepository.
func (s *Store) DeleteShare(ctx context.Context, kind workspace.Kind, resource, user id.ID) error {
	var n int64
	var err error
	if kind == workspace.KindLayout {
		n, err = s.q.DeleteLayoutShare(ctx, db.DeleteLayoutShareParams{LayoutID: uuid(resource), UserID: uuid(user)})
	} else {
		n, err = s.q.DeleteWatchlistShare(ctx, db.DeleteWatchlistShareParams{WatchlistID: uuid(resource), UserID: uuid(user)})
	}
	if err == nil && n == 0 {
		return workspace.ErrNotFound
	}
	return err
}

// Shares implements workspace.ShareRepository.
func (s *Store) Shares(ctx context.Context, kind workspace.Kind, resource id.ID) ([]workspace.Share, error) {
	var rows []db.ListLayoutSharesRow
	var err error
	if kind == workspace.KindLayout {
		rows, err = s.q.ListLayoutShares(ctx, uuid(resource))
	} else {
		var ws []db.ListWatchlistSharesRow
		ws, err = s.q.ListWatchlistShares(ctx, uuid(resource))
		for _, w := range ws {
			rows = append(rows, db.ListLayoutSharesRow(w))
		}
	}
	if err != nil {
		return nil, fmt.Errorf("shares: %w", err)
	}
	out := make([]workspace.Share, len(rows))
	for i, r := range rows {
		out[i] = workspace.Share{Kind: kind, Resource: resource, User: id.ID(r.UserID.Bytes), Username: r.Username, Access: workspace.Access(r.Access), CreatedAt: r.CreatedAt}
	}
	return out, nil
}

// SharedWith implements workspace.ShareRepository.
func (s *Store) SharedWith(ctx context.Context, user id.ID) ([]workspace.Shared, error) {
	ls, err := s.q.ListLayoutsSharedWith(ctx, uuid(user))
	if err != nil {
		return nil, fmt.Errorf("layouts shared: %w", err)
	}
	ws, err := s.q.ListWatchlistsSharedWith(ctx, uuid(user))
	if err != nil {
		return nil, fmt.Errorf("watchlists shared: %w", err)
	}
	out := make([]workspace.Shared, 0, len(ls)+len(ws))
	for _, r := range ls {
		out = append(out, workspace.Shared{Kind: workspace.KindLayout, Resource: id.ID(r.ID.Bytes), Name: r.Name, Owner: id.ID(r.OwnerID.Bytes), OwnerName: r.Username, Access: workspace.Access(r.Access), UpdatedAt: r.UpdatedAt})
	}
	for _, r := range ws {
		out = append(out, workspace.Shared{Kind: workspace.KindWatchlist, Resource: id.ID(r.ID.Bytes), Name: r.Name, Owner: id.ID(r.OwnerID.Bytes), OwnerName: r.Username, Access: workspace.Access(r.Access), UpdatedAt: r.UpdatedAt})
	}
	slices.SortStableFunc(out, func(a, b workspace.Shared) int {
		return strings.Compare(workspace.NameKey(a.Name), workspace.NameKey(b.Name))
	})
	return out, nil
}
