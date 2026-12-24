// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
)

// Sources implements marketdata.SourceRepository.
func (s *Store) Sources(ctx context.Context) ([]marketdata.Source, error) {
	rows, err := s.q.ListSources(ctx)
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
	r, err := s.q.GetSource(ctx, uuid(src))
	if errors.Is(err, pgx.ErrNoRows) {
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
			ID: uuid(src.ID), Connector: src.Connector, Name: src.Name, Slug: src.Slug, Settings: src.Settings,
			Credentials: credentials(src), Enabled: src.Enabled, Version: src.Version,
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
			Name: src.Name, Settings: src.Settings, Credentials: credentials(src), Enabled: src.Enabled,
			Version: src.Version, UpdatedAt: src.UpdatedAt, ID: uuid(src.ID), Expected: expected,
		})
		if err != nil || n > 0 {
			return err
		}
		if exists, err := q.SourceExists(ctx, uuid(src.ID)); err != nil || exists == 0 {
			return errors.Join(err, marketdata.ErrNotFound)
		}
		return marketdata.ErrVersionMismatch
	})
}

// DeleteSource implements marketdata.SourceRepository.
func (s *Store) DeleteSource(ctx context.Context, src id.ID) error {
	n, err := s.q.DeleteSource(ctx, uuid(src))
	if err != nil {
		return fmt.Errorf("delete source %s: %w", src, err)
	}
	if n == 0 {
		return fmt.Errorf("delete source %s: %w", src, marketdata.ErrNotFound)
	}
	return nil
}

func credentials(s marketdata.Source) *string {
	if s.Credentials == "" {
		return nil
	}
	return &s.Credentials
}

func source(r db.DataSource) marketdata.Source {
	out := marketdata.Source{
		ID: id.ID(r.ID.Bytes), Connector: r.Connector, Name: r.Name, Slug: r.Slug, Settings: r.Settings,
		Enabled: r.Enabled, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if r.Credentials != nil {
		out.Credentials = *r.Credentials
	}
	return out
}
