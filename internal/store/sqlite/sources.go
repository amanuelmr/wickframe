// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
)

// Sources implements marketdata.SourceRepository.
func (s *Store) Sources(ctx context.Context) ([]marketdata.Source, error) {
	rows, err := s.r.ListSources(ctx)
	if err != nil {
		return nil, fmt.Errorf("sources: %w", err)
	}
	out := make([]marketdata.Source, len(rows))
	for i, r := range rows {
		out[i] = source(r)
	}
	return out, nil
}

// Source implements marketdata.SourceRepository.
func (s *Store) Source(ctx context.Context, src id.ID) (marketdata.Source, error) {
	r, err := s.r.GetSource(ctx, src[:])
	if errors.Is(err, sql.ErrNoRows) {
		err = marketdata.ErrNotFound
	}
	if err != nil {
		return marketdata.Source{}, fmt.Errorf("source %s: %w", src, err)
	}
	return source(r), nil
}

// CreateSource implements marketdata.SourceRepository.
func (s *Store) CreateSource(ctx context.Context, src marketdata.Source) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		used, err := q.SlugConnector(ctx, src.Slug)
		if err != nil {
			return err
		}
		if len(used) > 0 && used[0] != src.Connector {
			return marketdata.ErrSlugConnector
		}
		if err := q.ReserveSlug(ctx, db.ReserveSlugParams{Slug: src.Slug, Connector: src.Connector}); err != nil {
			return err
		}
		n, err := q.InsertSource(ctx, db.InsertSourceParams{
			ID: src.ID[:], Connector: src.Connector, Name: src.Name, Slug: src.Slug, Settings: string(src.Settings),
			Credentials: credentials(src), Enabled: enabled(src), Version: int64(src.Version),
			CreatedAt: src.CreatedAt, UpdatedAt: src.UpdatedAt,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return marketdata.ErrSlugTaken
		}
		return nil
	})
}

// UpdateSource implements marketdata.SourceRepository.
func (s *Store) UpdateSource(ctx context.Context, src marketdata.Source, expected int32) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		n, err := q.UpdateSource(ctx, db.UpdateSourceParams{
			Name: src.Name, Settings: string(src.Settings), Credentials: credentials(src), Enabled: enabled(src),
			Version: int64(src.Version), UpdatedAt: src.UpdatedAt, ID: src.ID[:], Expected: int64(expected),
		})
		if err != nil || n > 0 {
			return err
		}
		if exists, err := q.SourceExists(ctx, src.ID[:]); err != nil || exists == 0 {
			return errors.Join(err, marketdata.ErrNotFound)
		}
		return marketdata.ErrVersionMismatch
	})
}

// DeleteSource implements marketdata.SourceRepository.
func (s *Store) DeleteSource(ctx context.Context, src id.ID) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		n, err := q.DeleteSource(ctx, src[:])
		if err == nil && n == 0 {
			err = marketdata.ErrNotFound
		}
		return err
	})
}

func credentials(s marketdata.Source) sql.NullString {
	return sql.NullString{String: s.Credentials, Valid: s.Credentials != ""}
}

func enabled(s marketdata.Source) int64 {
	if s.Enabled {
		return 1
	}
	return 0
}

func source(r db.DataSource) marketdata.Source {
	return marketdata.Source{
		ID: id.ID(r.ID), Connector: r.Connector, Name: r.Name, Slug: r.Slug, Settings: []byte(r.Settings),
		Credentials: r.Credentials.String, Enabled: r.Enabled == 1, Version: int32(r.Version), //nolint:gosec // stored from an int32
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
