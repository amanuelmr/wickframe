// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"fmt"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// Watchlists implements workspace.WatchlistRepository.
func (s *Store) Watchlists(ctx context.Context, owner id.ID, after string, limit int) ([]workspace.Watchlist, error) {
	rows, err := s.q.ListWatchlists(ctx, db.ListWatchlistsParams{OwnerID: uuid(owner), After: after, PageSize: int32(limit)}) //nolint:gosec // a page size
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
	r, err := s.q.GetWatchlist(ctx, db.GetWatchlistParams{ID: uuid(w), OwnerID: uuid(owner)})
	if err != nil {
		return workspace.Watchlist{}, fmt.Errorf("watchlist %s: %w", w, notFound(err))
	}
	items, err := s.q.WatchlistItems(ctx, uuid(w))
	if err != nil {
		return workspace.Watchlist{}, fmt.Errorf("watchlist %s items: %w", w, err)
	}
	section, key := make([]string, len(items)), make([]string, len(items))
	for i, it := range items {
		section[i] = it.Section
		if it.InstrumentKey != nil {
			key[i] = *it.InstrumentKey
		}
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
			ID: uuid(w.ID), OwnerID: uuid(owner), Name: w.Name, NameKey: workspace.NameKey(w.Name), Version: w.Version,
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
			Name: w.Name, NameKey: workspace.NameKey(w.Name), Version: w.Version, UpdatedAt: w.UpdatedAt,
			ID: uuid(w.ID), OwnerID: uuid(owner), Expected: expected,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return workspace.ErrVersionMismatch
		}
		if err := q.DeleteWatchlistItems(ctx, uuid(w.ID)); err != nil {
			return err
		}
		return insertItems(ctx, q, w)
	})
}

// DeleteWatchlist implements workspace.WatchlistRepository.
func (s *Store) DeleteWatchlist(ctx context.Context, owner, w id.ID) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		n, err := q.DeleteWatchlist(ctx, db.DeleteWatchlistParams{ID: uuid(w), OwnerID: uuid(owner)})
		if err != nil {
			return err
		}
		if n == 0 {
			return workspace.ErrNotFound
		}
		return q.DeleteWatchlistItems(ctx, uuid(w))
	})
}

func insertItems(ctx context.Context, q *db.Queries, w workspace.Watchlist) error {
	section, key := workspace.Rows(w.Sections)
	for i := range key {
		if err := q.InsertWatchlistItem(ctx, db.InsertWatchlistItemParams{
			WatchlistID: uuid(w.ID), Position: int32(i), Section: section[i], InstrumentKey: instrumentKey(key[i]), //nolint:gosec // at most MaxWatchlistItems
		}); err != nil {
			return err
		}
	}
	return nil
}

func checkWatchlistName(ctx context.Context, q *db.Queries, owner id.ID, w workspace.Watchlist) error {
	n, err := q.WatchlistNameTaken(ctx, db.WatchlistNameTakenParams{OwnerID: uuid(owner), NameKey: workspace.NameKey(w.Name), ID: uuid(w.ID)})
	if err != nil {
		return err
	}
	if n > 0 {
		return workspace.ErrNameTaken
	}
	return nil
}

func watchlist(r db.GetWatchlistRow) workspace.Watchlist {
	return workspace.Watchlist{ID: r.ID.Bytes, Name: r.Name, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

// instrumentKey is the stored key of a row, NULL for a section's header.
func instrumentKey(key string) *string {
	if key == "" {
		return nil
	}
	return &key
}
