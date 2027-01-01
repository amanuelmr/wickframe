// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/script"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
)

var _ script.Repository = (*Store)(nil)

// CreateScript implements script.Repository.
func (s *Store) CreateScript(ctx context.Context, sc script.Script) error {
	d, err := json.Marshal(sc.Declaration)
	if err != nil {
		return fmt.Errorf("create script: %w", err)
	}
	err = s.w.InsertScript(ctx, db.InsertScriptParams{
		ID: sc.ID[:], OwnerID: sc.Owner[:], Source: sc.Source, Declaration: string(d), Disabled: sc.Disabled,
		Version: int64(sc.Version), CreatedAt: sc.CreatedAt, UpdatedAt: sc.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("create script %s: %w", sc.ID, err)
	}
	return nil
}

// Script implements script.Repository.
func (s *Store) Script(ctx context.Context, owner, sc id.ID) (script.Script, error) {
	r, err := s.r.GetScript(ctx, db.GetScriptParams{ID: sc[:], OwnerID: owner[:]})
	return toScript(r, err)
}

// Scripts implements script.Repository.
func (s *Store) Scripts(ctx context.Context, owner id.ID) ([]script.Script, error) {
	rows, err := s.r.ListScripts(ctx, owner[:])
	if err != nil {
		return nil, fmt.Errorf("scripts: %w", err)
	}
	out := make([]script.Script, len(rows))
	for i, r := range rows {
		if out[i], err = toScript(r, nil); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// UpdateScript implements script.Repository.
func (s *Store) UpdateScript(ctx context.Context, sc script.Script, expected int32) error {
	d, err := json.Marshal(sc.Declaration)
	if err != nil {
		return fmt.Errorf("update script: %w", err)
	}
	return s.inTx(ctx, func(q *db.Queries) error {
		n, err := q.UpdateScript(ctx, db.UpdateScriptParams{
			Source: sc.Source, Declaration: string(d), Disabled: sc.Disabled, Version: int64(sc.Version), UpdatedAt: sc.UpdatedAt,
			ID: sc.ID[:], OwnerID: sc.Owner[:], Expected: int64(expected),
		})
		if err != nil || n > 0 {
			return err
		}
		if exists, err := q.ScriptExists(ctx, db.ScriptExistsParams{ID: sc.ID[:], OwnerID: sc.Owner[:]}); err != nil || exists == 0 {
			return cmpErr(err, script.ErrNotFound)
		}
		return script.ErrVersionMismatch
	})
}

// DisableScript implements script.Repository.
func (s *Store) DisableScript(ctx context.Context, sc id.ID, version int32, reason string) error {
	if err := s.w.DisableScript(ctx, db.DisableScriptParams{Disabled: reason, ID: sc[:], Version: int64(version)}); err != nil {
		return fmt.Errorf("disable script %s: %w", sc, err)
	}
	return nil
}

// DeleteScript implements script.Repository.
func (s *Store) DeleteScript(ctx context.Context, owner, sc id.ID) error {
	n, err := s.w.DeleteScript(ctx, db.DeleteScriptParams{ID: sc[:], OwnerID: owner[:]})
	if err != nil {
		return fmt.Errorf("delete script %s: %w", sc, err)
	}
	if n == 0 {
		return script.ErrNotFound
	}
	return nil
}

func toScript(r db.Script, err error) (script.Script, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return script.Script{}, script.ErrNotFound
	}
	if err != nil {
		return script.Script{}, fmt.Errorf("script: %w", err)
	}
	sc := script.Script{
		ID: id.ID(r.ID), Owner: id.ID(r.OwnerID), Source: r.Source, Disabled: r.Disabled,
		Version: int32(r.Version), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, //nolint:gosec // stored from an int32
	}
	if err := json.Unmarshal([]byte(r.Declaration), &sc.Declaration); err != nil {
		return script.Script{}, fmt.Errorf("script %s declaration: %w", sc.ID, err)
	}
	return sc, nil
}
