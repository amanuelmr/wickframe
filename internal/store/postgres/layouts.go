// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

var _ workspace.Repository = (*Store)(nil)

// Layouts implements workspace.LayoutRepository.
func (s *Store) Layouts(ctx context.Context, owner id.ID, after string, limit int) ([]workspace.Layout, error) {
	rows, err := s.q.ListLayouts(ctx, db.ListLayoutsParams{OwnerID: uuid(owner), After: after, PageSize: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("layouts: %w", err)
	}
	out := make([]workspace.Layout, len(rows))
	for i, r := range rows {
		out[i] = layout(db.GetLayoutRow(r))
	}
	return out, nil
}

// Layout implements workspace.LayoutRepository.
func (s *Store) Layout(ctx context.Context, owner, l id.ID) (workspace.Layout, error) {
	r, err := s.q.GetLayout(ctx, db.GetLayoutParams{ID: uuid(l), OwnerID: uuid(owner)})
	if err != nil {
		return workspace.Layout{}, fmt.Errorf("layout %s: %w", l, notFound(err))
	}
	return layout(r), nil
}

// CreateLayout implements workspace.LayoutRepository.
func (s *Store) CreateLayout(ctx context.Context, owner id.ID, l workspace.Layout, copyFrom *id.ID) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		if err := checkName(ctx, q, owner, l); err != nil {
			return err
		}
		if l.Default {
			if err := q.ClearDefault(ctx, uuid(owner)); err != nil {
				return err
			}
		}
		n, err := q.InsertLayout(ctx, db.InsertLayoutParams{
			ID: uuid(l.ID), OwnerID: uuid(owner), Name: l.Name, NameKey: workspace.NameKey(l.Name), Doc: l.Doc,
			SchemaVersion: l.SchemaVersion, IsDefault: l.Default, Version: l.Version,
			CreatedAt: l.CreatedAt, UpdatedAt: l.UpdatedAt,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return workspace.ErrVersionMismatch
		}
		if copyFrom == nil {
			return nil
		}
		if _, err := q.GetLayout(ctx, db.GetLayoutParams{ID: uuid(*copyFrom), OwnerID: uuid(owner)}); err != nil {
			return notFound(err)
		}
		rows, err := q.CopyDrawings(ctx, db.CopyDrawingsParams{OwnerID: uuid(owner), LayoutID: uuid(*copyFrom)})
		if err != nil {
			return err
		}
		for _, r := range rows {
			copied := id.New(time.UnixMilli(l.CreatedAt))
			if _, err := q.InsertDrawing(ctx, db.InsertDrawingParams{
				ID: uuid(copied), LayoutID: uuid(l.ID), OwnerID: uuid(owner), InstrumentKey: r.InstrumentKey, Tool: r.Tool,
				Anchors: r.Anchors, Style: r.Style, Text: r.Text, V: r.V, Z: r.Z, Locked: r.Locked, Hidden: r.Hidden,
				Version: 1, UpdatedAt: l.CreatedAt,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// UpdateLayout implements workspace.LayoutRepository.
func (s *Store) UpdateLayout(ctx context.Context, owner id.ID, l workspace.Layout, expected int32) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		if err := checkName(ctx, q, owner, l); err != nil {
			return err
		}
		if l.Default {
			if err := q.ClearDefault(ctx, uuid(owner)); err != nil {
				return err
			}
		}
		n, err := q.UpdateLayout(ctx, db.UpdateLayoutParams{
			Name: l.Name, NameKey: workspace.NameKey(l.Name), Doc: l.Doc, SchemaVersion: l.SchemaVersion,
			IsDefault: l.Default, Version: l.Version, UpdatedAt: l.UpdatedAt,
			ID: uuid(l.ID), OwnerID: uuid(owner), Expected: expected,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return workspace.ErrVersionMismatch
		}
		return nil
	})
}

// DeleteLayout implements workspace.LayoutRepository.
func (s *Store) DeleteLayout(ctx context.Context, owner, l id.ID) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		r, err := q.GetLayout(ctx, db.GetLayoutParams{ID: uuid(l), OwnerID: uuid(owner)})
		if err != nil {
			return notFound(err)
		}
		if n, err := q.CountLayouts(ctx, uuid(owner)); err != nil || n == 1 {
			return errors.Join(err, workspace.ErrLastLayout)
		}
		if err := q.DeleteLayoutDrawings(ctx, db.DeleteLayoutDrawingsParams{OwnerID: uuid(owner), LayoutID: uuid(l)}); err != nil {
			return err
		}
		if _, err := q.DeleteLayout(ctx, db.DeleteLayoutParams{ID: uuid(l), OwnerID: uuid(owner)}); err != nil {
			return err
		}
		if r.IsDefault {
			return q.DefaultNewest(ctx, uuid(owner))
		}
		return nil
	})
}

func (s *Store) inTx(ctx context.Context, f func(q *db.Queries) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return f(s.q.WithTx(tx)) })
}

func checkName(ctx context.Context, q *db.Queries, owner id.ID, l workspace.Layout) error {
	n, err := q.NameTaken(ctx, db.NameTakenParams{OwnerID: uuid(owner), NameKey: workspace.NameKey(l.Name), ID: uuid(l.ID)})
	if err != nil {
		return err
	}
	if n > 0 {
		return workspace.ErrNameTaken
	}
	return nil
}

func layout(r db.GetLayoutRow) workspace.Layout {
	return workspace.Layout{
		ID: r.ID.Bytes, Name: r.Name, Doc: r.Doc, Default: r.IsDefault, Drawings: int(r.Drawings),
		SchemaVersion: r.SchemaVersion, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return workspace.ErrNotFound
	}
	return err
}
