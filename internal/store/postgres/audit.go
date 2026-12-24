// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
)

// Append implements audit.Repository.
func (s *Store) Append(ctx context.Context, e audit.Entry) error {
	detail, err := json.Marshal(nonNil(e.Detail))
	if err != nil {
		return fmt.Errorf("append audit entry: %w", err)
	}
	var actor pgtype.UUID
	if e.Actor != (id.ID{}) {
		actor = uuid(e.Actor)
	}
	err = s.q.AppendAudit(ctx, db.AppendAuditParams{
		ID: uuid(e.ID), At: e.At, ActorID: actor, Action: string(e.Action), Target: e.Target, Ip: e.IP,
		UserAgent: e.UserAgent, Outcome: string(e.Outcome), Detail: detail,
	})
	if err != nil {
		return fmt.Errorf("append audit entry: %w", err)
	}
	return nil
}

// Entries implements audit.Repository.
func (s *Store) Entries(ctx context.Context, before id.ID, limit int) ([]audit.Entry, error) {
	rows, err := s.q.ListAudit(ctx, db.ListAuditParams{Before: uuid(auditBefore(before)), PageSize: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("audit entries: %w", err)
	}
	out := make([]audit.Entry, len(rows))
	for i, r := range rows {
		out[i] = audit.Entry{
			ID: r.ID.Bytes, At: r.At, Action: audit.Action(r.Action), Target: r.Target, IP: r.Ip,
			UserAgent: r.UserAgent, Outcome: audit.Outcome(r.Outcome),
		}
		if r.ActorID.Valid {
			out[i].Actor = r.ActorID.Bytes
		}
		if err := json.Unmarshal(r.Detail, &out[i].Detail); err != nil {
			return nil, fmt.Errorf("audit entry %s: %w", out[i].ID, err)
		}
	}
	return out, nil
}

// auditBefore is the cursor that lists from before, or from the newest when
// before is zero.
func auditBefore(before id.ID) id.ID {
	if before == (id.ID{}) {
		before = id.ID{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	}
	return before
}

func nonNil(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
