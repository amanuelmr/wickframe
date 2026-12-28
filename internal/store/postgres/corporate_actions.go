// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
)

var _ marketdata.CorporateActionRepository = (*Store)(nil)

// CorporateActions implements marketdata.CorporateActionRepository.
func (s *Store) CorporateActions(ctx context.Context, instrumentID int32) ([]marketdata.CorporateAction, error) {
	rows, err := s.q.CorporateActions(ctx, instrumentID)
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
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.DeleteCorporateActions(ctx, instrumentID); err != nil {
			return err //nolint:wrapcheck // wrapped below
		}
		for _, a := range as {
			if err := q.InsertCorporateAction(ctx, db.InsertCorporateActionParams{
				InstrumentID: instrumentID, ExDate: a.ExDate, Kind: string(a.Kind), Value: a.Value,
			}); err != nil {
				return err //nolint:wrapcheck // wrapped below
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("replace corporate actions of %d: %w", instrumentID, err)
	}
	return nil
}
