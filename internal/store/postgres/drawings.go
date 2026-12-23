// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

var _ workspace.DrawingRepository = (*Store)(nil)

// Drawings implements workspace.DrawingRepository.
func (s *Store) Drawings(ctx context.Context, owner, layout id.ID, instrument string) ([]workspace.Drawing, error) {
	rows, err := s.q.ListDrawings(ctx, db.ListDrawingsParams{OwnerID: uuid(owner), LayoutID: uuid(layout), InstrumentKey: instrument})
	if err != nil {
		return nil, fmt.Errorf("drawings %s: %w", instrument, err)
	}
	out := make([]workspace.Drawing, len(rows))
	for i, r := range rows {
		d := workspace.Drawing{
			ID: r.ID.Bytes, Instrument: r.InstrumentKey, Tool: workspace.Tool(r.Tool), Text: r.Text,
			V: r.V, Z: r.Z, Locked: r.Locked, Hidden: r.Hidden, Version: r.Version, UpdatedAt: r.UpdatedAt,
		}
		if err := json.Unmarshal(r.Anchors, &d.Anchors); err != nil {
			return nil, fmt.Errorf("drawing %s anchors: %w", d.ID, err)
		}
		if err := json.Unmarshal(r.Style, &d.Style); err != nil {
			return nil, fmt.Errorf("drawing %s style: %w", d.ID, err)
		}
		out[i] = d
	}
	return out, nil
}

// ApplyDrawings implements workspace.DrawingRepository.
func (s *Store) ApplyDrawings(ctx context.Context, owner, layout id.ID, changes []workspace.Change) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if _, err := q.GetLayout(ctx, db.GetLayoutParams{ID: uuid(layout), OwnerID: uuid(owner)}); err != nil {
			return fmt.Errorf("layout %s: %w", layout, notFound(err))
		}
		for _, c := range changes {
			d := c.Drawing
			var n int64
			var err error
			switch {
			case c.Delete:
				n, err = q.DeleteDrawing(ctx, db.DeleteDrawingParams{ID: uuid(d.ID), OwnerID: uuid(owner), LayoutID: uuid(layout), InstrumentKey: d.Instrument, Expected: c.Version})
			default:
				anchors, merr := json.Marshal(d.Anchors)
				if merr != nil {
					return fmt.Errorf("drawing %s anchors: %w", d.ID, merr)
				}
				style, merr := json.Marshal(d.Style)
				if merr != nil {
					return fmt.Errorf("drawing %s style: %w", d.ID, merr)
				}
				if c.Version == 0 {
					n, err = q.InsertDrawing(ctx, db.InsertDrawingParams{
						ID: uuid(d.ID), LayoutID: uuid(layout), OwnerID: uuid(owner), InstrumentKey: d.Instrument, Tool: string(d.Tool), Anchors: anchors, Style: style,
						Text: d.Text, V: d.V, Z: d.Z, Locked: d.Locked, Hidden: d.Hidden,
						Version: d.Version, UpdatedAt: d.UpdatedAt,
					})
				} else {
					n, err = q.UpdateDrawing(ctx, db.UpdateDrawingParams{
						InstrumentKey: d.Instrument, Tool: string(d.Tool), Anchors: anchors, Style: style,
						Text: d.Text, V: d.V, Z: d.Z, Locked: d.Locked, Hidden: d.Hidden,
						Version: d.Version, UpdatedAt: d.UpdatedAt, ID: uuid(d.ID), OwnerID: uuid(owner), LayoutID: uuid(layout), Expected: c.Version,
					})
				}
			}
			if err != nil {
				return fmt.Errorf("apply drawing %s: %w", d.ID, err)
			}
			if n == 0 {
				return fmt.Errorf("apply drawing %s: %w", d.ID, workspace.ErrVersionMismatch)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("apply drawings: %w", err)
	}
	return nil
}

func uuid(u id.ID) pgtype.UUID { return pgtype.UUID{Bytes: u, Valid: true} }
