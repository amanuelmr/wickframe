// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"fmt"

	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
)

// Due implements notify.Outbox.
func (s *Store) Due(ctx context.Context, now int64, limit int) ([]notify.Delivery, error) {
	rows, err := s.r.DueOutbox(ctx, db.DueOutboxParams{Now: now, PageSize: int64(limit)})
	if err != nil {
		return nil, fmt.Errorf("due outbox: %w", err)
	}
	out := make([]notify.Delivery, len(rows))
	for i, r := range rows {
		out[i] = notify.Delivery{ID: id.ID(r.ID), Event: id.ID(r.EventID), Key: r.IdempotencyKey, Attempts: int32(r.Attempts)} //nolint:gosec // a count of attempts
	}
	return out, nil
}

// Delivered implements notify.Outbox.
func (s *Store) Delivered(ctx context.Context, d id.ID, at int64) error {
	if err := s.w.MarkOutboxDelivered(ctx, db.MarkOutboxDeliveredParams{At: at, ID: d[:]}); err != nil {
		return fmt.Errorf("delivered %s: %w", d, err)
	}
	return nil
}
