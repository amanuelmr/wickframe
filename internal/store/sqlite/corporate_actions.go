// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"fmt"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
)

var _ marketdata.CorporateActionRepository = (*Store)(nil)

// CorporateActions implements marketdata.CorporateActionRepository.
func (s *Store) CorporateActions(ctx context.Context, instrumentID int32) ([]marketdata.CorporateAction, error) {
	rows, err := s.r.CorporateActions(ctx, int64(instrumentID))
	if err != nil {
		return nil, fmt.Errorf("corporate actions of %d: %w", instrumentID, err)
	}
	out := make([]marketdata.CorporateAction, len(rows))
	for i, r := range rows {
		out[i] = marketdata.CorporateAction{ExDate: r.ExDate, Kind: marketdata.ActionKind(r.Kind), Value: r.Value}
	}
	return out, nil
}

// ReplaceCorporateActions implements marketdata.CorporateActionRepository.
func (s *Store) ReplaceCorporateActions(ctx context.Context, instrumentID int32, as []marketdata.CorporateAction) error {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("replace corporate actions: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := s.queries(tx)
	if err := q.DeleteCorporateActions(ctx, int64(instrumentID)); err != nil {
		return fmt.Errorf("replace corporate actions of %d: %w", instrumentID, err)
	}
	for _, a := range as {
		if err := q.InsertCorporateAction(ctx, db.InsertCorporateActionParams{
			InstrumentID: int64(instrumentID), ExDate: a.ExDate, Kind: string(a.Kind), Value: a.Value,
		}); err != nil {
			return fmt.Errorf("replace corporate actions of %d: %w", instrumentID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("replace corporate actions: %w", err)
	}
	return nil
}
