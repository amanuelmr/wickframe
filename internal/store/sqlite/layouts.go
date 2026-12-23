// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

var _ workspace.Repository = (*Store)(nil)

// Layouts implements workspace.LayoutRepository.
func (s *Store) Layouts(ctx context.Context, owner id.ID, after string, limit int) ([]workspace.Layout, error) {
	rows, err := s.r.ListLayouts(ctx, db.ListLayoutsParams{OwnerID: owner[:], After: after, PageSize: int64(limit)})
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
	r, err := s.r.GetLayout(ctx, db.GetLayoutParams{ID: l[:], OwnerID: owner[:]})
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
			if err := q.ClearDefault(ctx, owner[:]); err != nil {
				return err
			}
		}
		n, err := q.InsertLayout(ctx, db.InsertLayoutParams{
			ID: l.ID[:], OwnerID: owner[:], Name: l.Name, NameKey: workspace.NameKey(l.Name), Doc: string(l.Doc),
			SchemaVersion: int64(l.SchemaVersion), IsDefault: flag(l.Default), Version: int64(l.Version),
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
		if _, err := q.GetLayout(ctx, db.GetLayoutParams{ID: copyFrom[:], OwnerID: owner[:]}); err != nil {
			return notFound(err)
		}
		rows, err := q.CopyDrawings(ctx, db.CopyDrawingsParams{OwnerID: owner[:], LayoutID: copyFrom[:]})
		if err != nil {
			return err
		}
		for _, r := range rows {
			copied := id.New(time.UnixMilli(l.CreatedAt))
			if _, err := q.InsertDrawing(ctx, db.InsertDrawingParams{
				ID: copied[:], LayoutID: l.ID[:], OwnerID: owner[:], InstrumentKey: r.InstrumentKey, Tool: r.Tool,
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
			if err := q.ClearDefault(ctx, owner[:]); err != nil {
				return err
			}
		}
		n, err := q.UpdateLayout(ctx, db.UpdateLayoutParams{
			Name: l.Name, NameKey: workspace.NameKey(l.Name), Doc: string(l.Doc), SchemaVersion: int64(l.SchemaVersion),
			IsDefault: flag(l.Default), Version: int64(l.Version), UpdatedAt: l.UpdatedAt,
			ID: l.ID[:], OwnerID: owner[:], Expected: int64(expected),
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
		r, err := q.GetLayout(ctx, db.GetLayoutParams{ID: l[:], OwnerID: owner[:]})
		if err != nil {
			return notFound(err)
		}
		if n, err := q.CountLayouts(ctx, owner[:]); err != nil || n == 1 {
			return errors.Join(err, workspace.ErrLastLayout)
		}
		if err := q.DeleteLayoutDrawings(ctx, db.DeleteLayoutDrawingsParams{OwnerID: owner[:], LayoutID: l[:]}); err != nil {
			return err
		}
		if _, err := q.DeleteLayout(ctx, db.DeleteLayoutParams{ID: l[:], OwnerID: owner[:]}); err != nil {
			return err
		}
		if r.IsDefault == 1 {
			return q.DefaultNewest(ctx, owner[:])
		}
		return nil
	})
}

func (s *Store) inTx(ctx context.Context, f func(q *db.Queries) error) error {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := f(s.w.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func checkName(ctx context.Context, q *db.Queries, owner id.ID, l workspace.Layout) error {
	n, err := q.NameTaken(ctx, db.NameTakenParams{OwnerID: owner[:], NameKey: workspace.NameKey(l.Name), ID: l.ID[:]})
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
		ID: id.ID(r.ID), Name: r.Name, Doc: []byte(r.Doc), Default: r.IsDefault == 1, Drawings: int(r.Drawings),
		SchemaVersion: int32(r.SchemaVersion), Version: int32(r.Version), //nolint:gosec // stored from an int32
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return workspace.ErrNotFound
	}
	return err
}
