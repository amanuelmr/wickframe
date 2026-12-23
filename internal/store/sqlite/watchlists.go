// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// Watchlists implements workspace.WatchlistRepository.
func (s *Store) Watchlists(ctx context.Context, owner id.ID, after string, limit int) ([]workspace.Watchlist, error) {
	rows, err := s.r.ListWatchlists(ctx, db.ListWatchlistsParams{OwnerID: owner[:], After: after, PageSize: int64(limit)})
	if err != nil {
		return nil, fmt.Errorf("watchlists: %w", err)
	}
	out := make([]workspace.Watchlist, len(rows))
	for i, r := range rows {
		out[i] = watchlist(db.GetWatchlistRow{ID: r.ID, Name: r.Name, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
		out[i].Items = int(r.Items)
	}
	return out, nil
}

// Watchlist implements workspace.WatchlistRepository.
func (s *Store) Watchlist(ctx context.Context, owner, w id.ID) (workspace.Watchlist, error) {
	r, err := s.r.GetWatchlist(ctx, db.GetWatchlistParams{ID: w[:], OwnerID: owner[:]})
	if err != nil {
		return workspace.Watchlist{}, fmt.Errorf("watchlist %s: %w", w, notFound(err))
	}
	items, err := s.r.WatchlistItems(ctx, w[:])
	if err != nil {
		return workspace.Watchlist{}, fmt.Errorf("watchlist %s items: %w", w, err)
	}
	section, key := make([]string, len(items)), make([]string, len(items))
	for i, it := range items {
		section[i], key[i] = it.Section, it.InstrumentKey.String
	}
	out := watchlist(r)
	out.Sections = workspace.FromRows(section, key)
	return out, nil
}

// CreateWatchlist implements workspace.WatchlistRepository.
func (s *Store) CreateWatchlist(ctx context.Context, owner id.ID, w workspace.Watchlist) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		if err := checkWatchlistName(ctx, q, owner, w); err != nil {
			return err
		}
		n, err := q.InsertWatchlist(ctx, db.InsertWatchlistParams{
			ID: w.ID[:], OwnerID: owner[:], Name: w.Name, NameKey: workspace.NameKey(w.Name), Version: int64(w.Version),
			CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return workspace.ErrVersionMismatch
		}
		return insertItems(ctx, q, w)
	})
}

// UpdateWatchlist implements workspace.WatchlistRepository.
func (s *Store) UpdateWatchlist(ctx context.Context, owner id.ID, w workspace.Watchlist, expected int32) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		if err := checkWatchlistName(ctx, q, owner, w); err != nil {
			return err
		}
		n, err := q.UpdateWatchlist(ctx, db.UpdateWatchlistParams{
			Name: w.Name, NameKey: workspace.NameKey(w.Name), Version: int64(w.Version), UpdatedAt: w.UpdatedAt,
			ID: w.ID[:], OwnerID: owner[:], Expected: int64(expected),
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return workspace.ErrVersionMismatch
		}
		if err := q.DeleteWatchlistItems(ctx, w.ID[:]); err != nil {
			return err
		}
		return insertItems(ctx, q, w)
	})
}

// DeleteWatchlist implements workspace.WatchlistRepository.
func (s *Store) DeleteWatchlist(ctx context.Context, owner, w id.ID) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		n, err := q.DeleteWatchlist(ctx, db.DeleteWatchlistParams{ID: w[:], OwnerID: owner[:]})
		if err != nil {
			return err
		}
		if n == 0 {
			return workspace.ErrNotFound
		}
		return q.DeleteWatchlistItems(ctx, w[:])
	})
}

func insertItems(ctx context.Context, q *db.Queries, w workspace.Watchlist) error {
	section, key := workspace.Rows(w.Sections)
	for i := range key {
		if err := q.InsertWatchlistItem(ctx, db.InsertWatchlistItemParams{
			WatchlistID: w.ID[:], Position: int64(i), Section: section[i], InstrumentKey: sql.NullString{String: key[i], Valid: key[i] != ""},
		}); err != nil {
			return err
		}
	}
	return nil
}

func checkWatchlistName(ctx context.Context, q *db.Queries, owner id.ID, w workspace.Watchlist) error {
	n, err := q.WatchlistNameTaken(ctx, db.WatchlistNameTakenParams{OwnerID: owner[:], NameKey: workspace.NameKey(w.Name), ID: w.ID[:]})
	if err != nil {
		return err
	}
	if n > 0 {
		return workspace.ErrNameTaken
	}
	return nil
}

func watchlist(r db.GetWatchlistRow) workspace.Watchlist {
	return workspace.Watchlist{
		ID: id.ID(r.ID), Name: r.Name, Version: int32(r.Version), //nolint:gosec // stored from an int32
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
