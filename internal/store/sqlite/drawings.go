// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

var _ workspace.DrawingRepository = (*Store)(nil)

// Drawings implements workspace.DrawingRepository.
func (s *Store) Drawings(ctx context.Context, owner, layout id.ID, instrument string) ([]workspace.Drawing, error) {
	rows, err := s.r.ListDrawings(ctx, db.ListDrawingsParams{OwnerID: owner[:], LayoutID: layout[:], InstrumentKey: instrument})
	if err != nil {
		return nil, fmt.Errorf("drawings %s: %w", instrument, err)
	}
	out := make([]workspace.Drawing, len(rows))
	for i, r := range rows {
		d := workspace.Drawing{
			ID: id.ID(r.ID), Instrument: r.InstrumentKey, Tool: workspace.Tool(r.Tool), Text: r.Text,
			V: int32(r.V), Z: int32(r.Z), Version: int32(r.Version), //nolint:gosec // stored from an int32
			Locked: r.Locked == 1, Hidden: r.Hidden == 1, UpdatedAt: r.UpdatedAt,
		}
		if err := json.Unmarshal([]byte(r.Anchors), &d.Anchors); err != nil {
			return nil, fmt.Errorf("drawing %s anchors: %w", d.ID, err)
		}
		if err := json.Unmarshal([]byte(r.Style), &d.Style); err != nil {
			return nil, fmt.Errorf("drawing %s style: %w", d.ID, err)
		}
		out[i] = d
	}
	return out, nil
}

// ApplyDrawings implements workspace.DrawingRepository.
func (s *Store) ApplyDrawings(ctx context.Context, owner, layout id.ID, changes []workspace.Change) error {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("apply drawings: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := s.w.WithTx(tx)
	if _, err := q.GetLayout(ctx, db.GetLayoutParams{ID: layout[:], OwnerID: owner[:]}); err != nil {
		return fmt.Errorf("layout %s: %w", layout, notFound(err))
	}
	for _, c := range changes {
		d := c.Drawing
		var n int64
		switch {
		case c.Delete:
			n, err = q.DeleteDrawing(ctx, db.DeleteDrawingParams{ID: d.ID[:], OwnerID: owner[:], LayoutID: layout[:], InstrumentKey: d.Instrument, Expected: int64(c.Version)})
		default:
			anchors, style, merr := marshal(d)
			if merr != nil {
				return merr
			}
			if c.Version == 0 {
				n, err = q.InsertDrawing(ctx, db.InsertDrawingParams{
					ID: d.ID[:], LayoutID: layout[:], OwnerID: owner[:], InstrumentKey: d.Instrument, Tool: string(d.Tool), Anchors: anchors, Style: style,
					Text: d.Text, V: int64(d.V), Z: int64(d.Z), Locked: flag(d.Locked), Hidden: flag(d.Hidden),
					Version: int64(d.Version), UpdatedAt: d.UpdatedAt,
				})
			} else {
				n, err = q.UpdateDrawing(ctx, db.UpdateDrawingParams{
					InstrumentKey: d.Instrument, Tool: string(d.Tool), Anchors: anchors, Style: style,
					Text: d.Text, V: int64(d.V), Z: int64(d.Z), Locked: flag(d.Locked), Hidden: flag(d.Hidden),
					Version: int64(d.Version), UpdatedAt: d.UpdatedAt, ID: d.ID[:], OwnerID: owner[:], LayoutID: layout[:], Expected: int64(c.Version),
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
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("apply drawings: %w", err)
	}
	return nil
}

func marshal(d workspace.Drawing) (anchors, style string, err error) {
	a, err := json.Marshal(d.Anchors)
	if err != nil {
		return "", "", fmt.Errorf("drawing %s anchors: %w", d.ID, err)
	}
	st, err := json.Marshal(d.Style)
	if err != nil {
		return "", "", fmt.Errorf("drawing %s style: %w", d.ID, err)
	}
	return string(a), string(st), nil
}

func flag(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
