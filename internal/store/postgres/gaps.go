// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
)

var _ marketdata.GapRepository = (*Store)(nil)

// AddGap implements marketdata.GapRepository.
func (s *Store) AddGap(ctx context.Context, g marketdata.Gap) error {
	err := s.q.InsertGap(ctx, db.InsertGapParams{
		ID: pgtype.UUID{Bytes: g.ID, Valid: true}, InstrumentID: g.InstrumentID, Tf: int16(g.TF), FromT: g.From, ToT: g.To,
		Reason: string(g.Reason), Status: string(g.Status), UpdatedAt: g.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("add gap %d/%d [%d, %d): %w", g.InstrumentID, g.TF, g.From, g.To, err)
	}
	return nil
}

// OpenGaps implements marketdata.GapRepository.
func (s *Store) OpenGaps(ctx context.Context, sr marketdata.Series) ([]marketdata.Gap, error) {
	rows, err := s.q.SeriesGaps(ctx, db.SeriesGapsParams{InstrumentID: sr.InstrumentID, Tf: int16(sr.TF), Status: string(marketdata.GapPending)})
	if err != nil {
		return nil, fmt.Errorf("open gaps %d/%d: %w", sr.InstrumentID, sr.TF, err)
	}
	return gaps(rows), nil
}

// UnrecoverableGaps implements marketdata.GapRepository.
func (s *Store) UnrecoverableGaps(ctx context.Context, sr marketdata.Series, r marketdata.Range) ([]marketdata.Gap, error) {
	rows, err := s.q.SeriesGapsIn(ctx, db.SeriesGapsInParams{
		InstrumentID: sr.InstrumentID, Tf: int16(sr.TF), Status: string(marketdata.GapUnrecoverable), ToT: r.To, FromT: r.From,
	})
	if err != nil {
		return nil, fmt.Errorf("unrecoverable gaps %d/%d: %w", sr.InstrumentID, sr.TF, err)
	}
	return gaps(rows), nil
}

// PendingGaps implements marketdata.GapRepository.
func (s *Store) PendingGaps(ctx context.Context) ([]marketdata.Gap, error) {
	rows, err := s.q.GapsWithStatus(ctx, string(marketdata.GapPending))
	if err != nil {
		return nil, fmt.Errorf("pending gaps: %w", err)
	}
	return gaps(rows), nil
}

// SetGapStatus implements marketdata.GapRepository.
func (s *Store) SetGapStatus(ctx context.Context, gapID id.ID, status marketdata.GapStatus, at int64) error {
	n, err := s.q.SetGapStatus(ctx, db.SetGapStatusParams{Status: string(status), UpdatedAt: at, ID: pgtype.UUID{Bytes: gapID, Valid: true}})
	if err == nil && n == 0 {
		err = marketdata.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("set gap %s %s: %w", gapID, status, err)
	}
	return nil
}

func gaps(rows []db.CandleGap) []marketdata.Gap {
	out := make([]marketdata.Gap, len(rows))
	for i, r := range rows {
		out[i] = marketdata.Gap{
			ID:     r.ID.Bytes,
			Series: marketdata.Series{InstrumentID: r.InstrumentID, TF: marketdata.Timeframe(r.Tf)},
			Range:  marketdata.Range{From: r.FromT, To: r.ToT},
			Reason: marketdata.GapReason(r.Reason), Status: marketdata.GapStatus(r.Status), UpdatedAt: r.UpdatedAt,
		}
	}
	return out
}
