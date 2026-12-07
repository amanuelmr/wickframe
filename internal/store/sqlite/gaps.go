// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"fmt"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
)

var _ marketdata.GapRepository = (*Store)(nil)

// AddGap implements marketdata.GapRepository.
func (s *Store) AddGap(ctx context.Context, g marketdata.Gap) error {
	err := s.w.InsertGap(ctx, db.InsertGapParams{
		ID: g.ID[:], InstrumentID: int64(g.InstrumentID), Tf: int64(g.TF), FromT: g.From, ToT: g.To,
		Reason: string(g.Reason), Status: string(g.Status), UpdatedAt: g.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("add gap %d/%d [%d, %d): %w", g.InstrumentID, g.TF, g.From, g.To, err)
	}
	return nil
}

// OpenGaps implements marketdata.GapRepository.
func (s *Store) OpenGaps(ctx context.Context, sr marketdata.Series) ([]marketdata.Gap, error) {
	rows, err := s.r.SeriesGaps(ctx, db.SeriesGapsParams{InstrumentID: int64(sr.InstrumentID), Tf: int64(sr.TF), Status: string(marketdata.GapPending)})
	if err != nil {
		return nil, fmt.Errorf("open gaps %d/%d: %w", sr.InstrumentID, sr.TF, err)
	}
	return gaps(rows), nil
}

// UnrecoverableGaps implements marketdata.GapRepository.
func (s *Store) UnrecoverableGaps(ctx context.Context, sr marketdata.Series, r marketdata.Range) ([]marketdata.Gap, error) {
	rows, err := s.r.SeriesGapsIn(ctx, db.SeriesGapsInParams{
		InstrumentID: int64(sr.InstrumentID), Tf: int64(sr.TF), Status: string(marketdata.GapUnrecoverable), ToT: r.To, FromT: r.From,
	})
	if err != nil {
		return nil, fmt.Errorf("unrecoverable gaps %d/%d: %w", sr.InstrumentID, sr.TF, err)
	}
	return gaps(rows), nil
}

// PendingGaps implements marketdata.GapRepository.
func (s *Store) PendingGaps(ctx context.Context) ([]marketdata.Gap, error) {
	rows, err := s.r.GapsWithStatus(ctx, string(marketdata.GapPending))
	if err != nil {
		return nil, fmt.Errorf("pending gaps: %w", err)
	}
	return gaps(rows), nil
}

// SetGapStatus implements marketdata.GapRepository.
func (s *Store) SetGapStatus(ctx context.Context, gapID id.ID, status marketdata.GapStatus, at int64) error {
	n, err := s.w.SetGapStatus(ctx, db.SetGapStatusParams{Status: string(status), UpdatedAt: at, ID: gapID[:]})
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
			ID: id.ID(r.ID),
			Series: marketdata.Series{
				InstrumentID: int32(r.InstrumentID),      //nolint:gosec // stored from an int32
				TF:           marketdata.Timeframe(r.Tf), //nolint:gosec // stored from an int16
			},
			Range:  marketdata.Range{From: r.FromT, To: r.ToT},
			Reason: marketdata.GapReason(r.Reason), Status: marketdata.GapStatus(r.Status), UpdatedAt: r.UpdatedAt,
		}
	}
	return out
}
