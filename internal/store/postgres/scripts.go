// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/script"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
)

var _ script.Repository = (*Store)(nil)

// CreateScript implements script.Repository.
func (s *Store) CreateScript(ctx context.Context, sc script.Script) error {
	d, err := json.Marshal(sc.Declaration)
	if err != nil {
		return fmt.Errorf("create script: %w", err)
	}
	err = s.q.InsertScript(ctx, db.InsertScriptParams{
		ID: uuid(sc.ID), OwnerID: uuid(sc.Owner), Source: sc.Source, Declaration: d, Disabled: sc.Disabled,
		Version: sc.Version, CreatedAt: sc.CreatedAt, UpdatedAt: sc.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("create script %s: %w", sc.ID, err)
	}
	return nil
}

// Script implements script.Repository.
func (s *Store) Script(ctx context.Context, owner, sc id.ID) (script.Script, error) {
	r, err := s.q.GetScript(ctx, db.GetScriptParams{ID: uuid(sc), OwnerID: uuid(owner)})
	return toScript(r, err)
}

// Scripts implements script.Repository.
func (s *Store) Scripts(ctx context.Context, owner id.ID) ([]script.Script, error) {
	rows, err := s.q.ListScripts(ctx, uuid(owner))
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
			Source: sc.Source, Declaration: d, Disabled: sc.Disabled, Version: sc.Version, UpdatedAt: sc.UpdatedAt,
			ID: uuid(sc.ID), OwnerID: uuid(sc.Owner), Expected: expected,
		})
		if err != nil || n > 0 {
			return err
		}
		if exists, err := q.ScriptExists(ctx, db.ScriptExistsParams{ID: uuid(sc.ID), OwnerID: uuid(sc.Owner)}); err != nil || exists == 0 {
			return cmpErr(err, script.ErrNotFound)
		}
		return script.ErrVersionMismatch
	})
}

// DisableScript implements script.Repository.
func (s *Store) DisableScript(ctx context.Context, sc id.ID, version int32, reason string) error {
	if err := s.q.DisableScript(ctx, db.DisableScriptParams{Disabled: reason, ID: uuid(sc), Version: version}); err != nil {
		return fmt.Errorf("disable script %s: %w", sc, err)
	}
	return nil
}

// DeleteScript implements script.Repository.
func (s *Store) DeleteScript(ctx context.Context, owner, sc id.ID) error {
	n, err := s.q.DeleteScript(ctx, db.DeleteScriptParams{ID: uuid(sc), OwnerID: uuid(owner)})
	if err != nil {
		return fmt.Errorf("delete script %s: %w", sc, err)
	}
	if n == 0 {
		return script.ErrNotFound
	}
	return nil
}

func toScript(r db.Script, err error) (script.Script, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return script.Script{}, script.ErrNotFound
	}
	if err != nil {
		return script.Script{}, fmt.Errorf("script: %w", err)
	}
	sc := script.Script{
		ID: r.ID.Bytes, Owner: r.OwnerID.Bytes, Source: r.Source, Disabled: r.Disabled,
		Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if err := json.Unmarshal(r.Declaration, &sc.Declaration); err != nil {
		return script.Script{}, fmt.Errorf("script %s declaration: %w", sc.ID, err)
	}
	return sc, nil
}
