// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"fmt"

	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
)

// Due implements notify.Outbox.
func (s *Store) Due(ctx context.Context, now int64, limit int) ([]notify.Delivery, error) {
	rows, err := s.q.DueOutbox(ctx, db.DueOutboxParams{Now: now, PageSize: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("due outbox: %w", err)
	}
	out := make([]notify.Delivery, len(rows))
	for i, r := range rows {
		out[i] = notify.Delivery{ID: r.ID.Bytes, Event: r.EventID.Bytes, Key: r.IdempotencyKey, Attempts: r.Attempts}
	}
	return out, nil
}

// Delivered implements notify.Outbox.
func (s *Store) Delivered(ctx context.Context, d id.ID, at int64) error {
	if err := s.q.MarkOutboxDelivered(ctx, db.MarkOutboxDeliveredParams{At: at, ID: uuid(d)}); err != nil {
		return fmt.Errorf("delivered %s: %w", d, err)
	}
	return nil
}
