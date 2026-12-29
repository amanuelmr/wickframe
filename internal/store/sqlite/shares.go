// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// Access implements workspace.ShareRepository.
func (s *Store) Access(ctx context.Context, kind workspace.Kind, resource, user id.ID) (id.ID, workspace.Access, error) {
	var r db.LayoutAccessRow
	var err error
	if kind == workspace.KindLayout {
		r, err = s.r.LayoutAccess(ctx, db.LayoutAccessParams{ID: resource[:], UserID: user[:]})
	} else {
		var w db.WatchlistAccessRow
		w, err = s.r.WatchlistAccess(ctx, db.WatchlistAccessParams{ID: resource[:], UserID: user[:]})
		r = db.LayoutAccessRow(w)
	}
	if err != nil {
		return id.ID{}, "", notFound(err)
	}
	owner := id.ID(r.OwnerID)
	switch {
	case owner == user:
		return owner, workspace.AccessOwner, nil
	case r.Access.Valid:
		return owner, workspace.Access(r.Access.String), nil
	}
	return id.ID{}, "", workspace.ErrNotFound
}

// PutShare implements workspace.ShareRepository.
func (s *Store) PutShare(ctx context.Context, sh workspace.Share) error {
	if sh.Kind == workspace.KindLayout {
		return s.w.PutLayoutShare(ctx, db.PutLayoutShareParams{LayoutID: sh.Resource[:], UserID: sh.User[:], Access: string(sh.Access), CreatedAt: sh.CreatedAt})
	}
	return s.w.PutWatchlistShare(ctx, db.PutWatchlistShareParams{WatchlistID: sh.Resource[:], UserID: sh.User[:], Access: string(sh.Access), CreatedAt: sh.CreatedAt})
}

// DeleteShare implements workspace.ShareRepository.
func (s *Store) DeleteShare(ctx context.Context, kind workspace.Kind, resource, user id.ID) error {
	var n int64
	var err error
	if kind == workspace.KindLayout {
		n, err = s.w.DeleteLayoutShare(ctx, db.DeleteLayoutShareParams{LayoutID: resource[:], UserID: user[:]})
	} else {
		n, err = s.w.DeleteWatchlistShare(ctx, db.DeleteWatchlistShareParams{WatchlistID: resource[:], UserID: user[:]})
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
		rows, err = s.r.ListLayoutShares(ctx, resource[:])
	} else {
		var ws []db.ListWatchlistSharesRow
		ws, err = s.r.ListWatchlistShares(ctx, resource[:])
		for _, w := range ws {
			rows = append(rows, db.ListLayoutSharesRow(w))
		}
	}
	if err != nil {
		return nil, fmt.Errorf("shares: %w", err)
	}
	out := make([]workspace.Share, len(rows))
	for i, r := range rows {
		out[i] = workspace.Share{Kind: kind, Resource: resource, User: id.ID(r.UserID), Username: r.Username, Access: workspace.Access(r.Access), CreatedAt: r.CreatedAt}
	}
	return out, nil
}

// SharedWith implements workspace.ShareRepository.
func (s *Store) SharedWith(ctx context.Context, user id.ID) ([]workspace.Shared, error) {
	ls, err := s.r.ListLayoutsSharedWith(ctx, user[:])
	if err != nil {
		return nil, fmt.Errorf("layouts shared: %w", err)
	}
	ws, err := s.r.ListWatchlistsSharedWith(ctx, user[:])
	if err != nil {
		return nil, fmt.Errorf("watchlists shared: %w", err)
	}
	out := make([]workspace.Shared, 0, len(ls)+len(ws))
	for _, r := range ls {
		out = append(out, workspace.Shared{Kind: workspace.KindLayout, Resource: id.ID(r.ID), Name: r.Name, Owner: id.ID(r.OwnerID), OwnerName: r.Username, Access: workspace.Access(r.Access), UpdatedAt: r.UpdatedAt})
	}
	for _, r := range ws {
		out = append(out, workspace.Shared{Kind: workspace.KindWatchlist, Resource: id.ID(r.ID), Name: r.Name, Owner: id.ID(r.OwnerID), OwnerName: r.Username, Access: workspace.Access(r.Access), UpdatedAt: r.UpdatedAt})
	}
	slices.SortStableFunc(out, func(a, b workspace.Shared) int {
		return strings.Compare(workspace.NameKey(a.Name), workspace.NameKey(b.Name))
	})
	return out, nil
}
