// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
)

var _ notify.Repository = (*Store)(nil)

// Claim implements notify.Outbox.
func (s *Store) Claim(ctx context.Context, now, until int64, limit int) ([]notify.Delivery, error) {
	rows, err := s.q.ClaimOutbox(ctx, db.ClaimOutboxParams{Until: until, Now: now, PageSize: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("claim outbox: %w", err)
	}
	out := make([]notify.Delivery, len(rows))
	for i, r := range rows {
		out[i] = notify.Delivery{
			ID: r.ID.Bytes, Event: r.EventID.Bytes, SystemEvent: r.SystemEventID.Bytes, Channel: r.ChannelID.Bytes, Key: r.IdempotencyKey, Attempts: r.Attempts,
		}
	}
	return out, nil
}

// Backlog implements notify.Repository.
func (s *Store) Backlog(ctx context.Context) (pending, failed int64, err error) {
	rows, err := s.q.CountOutbox(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("count outbox: %w", err)
	}
	for _, r := range rows {
		switch notify.Status(r.Status) {
		case notify.Pending:
			pending = r.N
		case notify.Failed:
			failed = r.N
		case notify.Delivered:
		}
	}
	return pending, failed, nil
}

// SystemEvent implements notify.Outbox.
func (s *Store) SystemEvent(ctx context.Context, event id.ID) (notify.Event, error) {
	r, err := s.q.GetSystemEvent(ctx, uuid(event))
	if errors.Is(err, pgx.ErrNoRows) {
		return notify.Event{}, notify.ErrNotFound
	}
	if err != nil {
		return notify.Event{}, fmt.Errorf("event %s: %w", event, err)
	}
	ev := notify.Event{ID: r.ID.Bytes, Type: r.Type, At: r.CreatedAt}
	var payload any = &ev.Source
	if strings.HasPrefix(ev.Type, notify.AuthPrefix) {
		ev.Auth = &notify.AuthEvent{}
		payload = ev.Auth
	}
	if err := json.Unmarshal(r.Data, payload); err != nil {
		return notify.Event{}, fmt.Errorf("event %s: %w", event, err)
	}
	return ev, nil
}

// AddSystemEvent implements notify.Repository.
func (s *Store) AddSystemEvent(ctx context.Context, ev notify.Event, deliveries []notify.Delivery) error {
	var payload any = ev.Source
	if ev.Auth != nil {
		payload = ev.Auth
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("add event: %w", err)
	}
	err = s.inTx(ctx, func(q *db.Queries) error {
		if err := q.InsertSystemEvent(ctx, db.InsertSystemEventParams{ID: uuid(ev.ID), Type: ev.Type, Data: data, CreatedAt: ev.At}); err != nil {
			return err //nolint:wrapcheck // wrapped below
		}
		for _, d := range deliveries {
			err := q.InsertSystemOutbox(ctx, db.InsertSystemOutboxParams{ID: uuid(d.ID), SystemEventID: uuid(ev.ID), ChannelID: uuid(d.Channel), IdempotencyKey: d.Key, At: ev.At})
			if err != nil {
				return err //nolint:wrapcheck // wrapped below
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("add event %s: %w", ev.ID, err)
	}
	return nil
}

// EnabledChannels implements notify.Repository.
func (s *Store) EnabledChannels(ctx context.Context, kind notify.Kind) ([]notify.Channel, error) {
	rows, err := s.q.ListEnabledChannels(ctx, string(kind))
	if err != nil {
		return nil, fmt.Errorf("enabled channels: %w", err)
	}
	out := make([]notify.Channel, len(rows))
	for i, r := range rows {
		if out[i], err = toChannel(r, nil); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Finish implements notify.Outbox.
func (s *Store) Finish(ctx context.Context, f notify.Finish) error {
	a := f.Attempt
	err := s.inTx(ctx, func(q *db.Queries) error {
		err := q.InsertAttempt(ctx, db.InsertAttemptParams{
			ID: uuid(a.ID), OutboxID: uuid(a.Delivery), At: a.At, DurationMs: a.DurationMS, Result: string(a.Result),
			HttpStatus: nonZero(a.HTTPStatus), Error: nonZero(a.Error),
		})
		if err != nil {
			return err
		}
		err = q.FinishOutbox(ctx, db.FinishOutboxParams{
			Status: string(f.Status), NextAttemptAt: f.NextAt, LastError: nonZero(a.Error), At: a.At, ID: uuid(a.Delivery),
		})
		if err != nil || f.Problem == nil || f.Channel == (id.ID{}) {
			return err
		}
		return q.SetChannelProblem(ctx, db.SetChannelProblemParams{Problem: *f.Problem, ID: uuid(f.Channel)})
	})
	if err != nil {
		return fmt.Errorf("finish delivery %s: %w", a.Delivery, err)
	}
	return nil
}

// Deliveries implements notify.Repository.
func (s *Store) Deliveries(ctx context.Context, owner id.ID, status notify.Status, alert, before id.ID, limit int) ([]notify.DeliveryView, error) {
	rows, err := s.q.ListDeliveries(ctx, db.ListDeliveriesParams{OwnerID: uuid(owner), Before: cursor(before), Status: string(status), Alert: pgtype.UUID{Bytes: alert, Valid: alert != id.ID{}}, PageSize: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("deliveries: %w", err)
	}
	out := make([]notify.DeliveryView, len(rows))
	for i, r := range rows {
		out[i] = toDelivery(db.GetDeliveryRow(r))
	}
	return out, nil
}

// Delivery implements notify.Repository.
func (s *Store) Delivery(ctx context.Context, owner, d id.ID) (notify.DeliveryView, []notify.Attempt, error) {
	r, err := s.q.GetDelivery(ctx, db.GetDeliveryParams{ID: uuid(d), OwnerID: uuid(owner)})
	if errors.Is(err, pgx.ErrNoRows) {
		return notify.DeliveryView{}, nil, notify.ErrNotFound
	}
	if err != nil {
		return notify.DeliveryView{}, nil, fmt.Errorf("delivery %s: %w", d, err)
	}
	rows, err := s.q.ListAttempts(ctx, uuid(d))
	if err != nil {
		return notify.DeliveryView{}, nil, fmt.Errorf("delivery %s attempts: %w", d, err)
	}
	as := make([]notify.Attempt, len(rows))
	for i, a := range rows {
		as[i] = notify.Attempt{
			ID: a.ID.Bytes, Delivery: a.OutboxID.Bytes, At: a.At, DurationMS: a.DurationMs, Result: notify.Result(a.Result),
			HTTPStatus: deref(a.HttpStatus), Error: deref(a.Error),
		}
	}
	return toDelivery(r), as, nil
}

// RetryDelivery implements notify.Repository.
func (s *Store) RetryDelivery(ctx context.Context, owner, d id.ID, now int64) error {
	n, err := s.q.RetryDelivery(ctx, db.RetryDeliveryParams{Now: now, ID: uuid(d), OwnerID: uuid(owner)})
	if err != nil {
		return fmt.Errorf("retry delivery %s: %w", d, err)
	}
	if n == 0 {
		return notify.ErrNotFound
	}
	return nil
}

func toDelivery(r db.GetDeliveryRow) notify.DeliveryView {
	return notify.DeliveryView{
		ID: r.ID.Bytes, Event: r.EventID.Bytes, Type: r.EventType, Alert: r.AlertID.Bytes, AlertName: r.AlertName, Channel: r.ChannelID.Bytes,
		ChannelName: r.ChannelName, Kind: notify.Kind(r.Kind), Status: notify.Status(r.Status), Attempts: r.Attempts,
		NextAt: r.NextAttemptAt, LastError: r.LastError, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// CreateChannel implements notify.Repository.
func (s *Store) CreateChannel(ctx context.Context, c notify.Channel) error {
	settings, err := json.Marshal(c.Settings)
	if err != nil {
		return fmt.Errorf("create channel: %w", err)
	}
	err = s.q.InsertChannel(ctx, db.InsertChannelParams{
		ID: uuid(c.ID), OwnerID: uuid(c.Owner), Kind: string(c.Kind), Name: c.Name, Settings: settings, Secrets: c.Secrets,
		Enabled: c.Enabled, Problem: c.Problem, Version: c.Version, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("create channel %s: %w", c.ID, err)
	}
	return nil
}

// Channel implements notify.Repository.
func (s *Store) Channel(ctx context.Context, owner, c id.ID) (notify.Channel, error) {
	r, err := s.q.GetChannel(ctx, db.GetChannelParams{ID: uuid(c), OwnerID: uuid(owner)})
	return toChannel(r, err)
}

// ChannelByID implements notify.Repository.
func (s *Store) ChannelByID(ctx context.Context, c id.ID) (notify.Channel, error) {
	r, err := s.q.GetChannelByID(ctx, uuid(c))
	return toChannel(r, err)
}

// Channels implements notify.Repository.
func (s *Store) Channels(ctx context.Context, owner id.ID) ([]notify.Channel, error) {
	rows, err := s.q.ListChannels(ctx, uuid(owner))
	if err != nil {
		return nil, fmt.Errorf("channels: %w", err)
	}
	out := make([]notify.Channel, len(rows))
	for i, r := range rows {
		if out[i], err = toChannel(r, nil); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// UpdateChannel implements notify.Repository.
func (s *Store) UpdateChannel(ctx context.Context, c notify.Channel, expected int32) error {
	settings, err := json.Marshal(c.Settings)
	if err != nil {
		return fmt.Errorf("update channel: %w", err)
	}
	return s.inTx(ctx, func(q *db.Queries) error {
		n, err := q.UpdateChannel(ctx, db.UpdateChannelParams{
			Name: c.Name, Settings: settings, Secrets: c.Secrets, Enabled: c.Enabled, Version: c.Version,
			UpdatedAt: c.UpdatedAt, ID: uuid(c.ID), OwnerID: uuid(c.Owner), Expected: expected,
		})
		if err != nil || n > 0 {
			return err
		}
		if exists, err := q.ChannelExists(ctx, db.ChannelExistsParams{ID: uuid(c.ID), OwnerID: uuid(c.Owner)}); err != nil || exists == 0 {
			return cmpErr(err, notify.ErrNotFound)
		}
		return notify.ErrVersionMismatch
	})
}

// DeleteChannel implements notify.Repository.
func (s *Store) DeleteChannel(ctx context.Context, owner, c id.ID) error {
	n, err := s.q.DeleteChannel(ctx, db.DeleteChannelParams{ID: uuid(c), OwnerID: uuid(owner)})
	if err != nil {
		return fmt.Errorf("delete channel %s: %w", c, err)
	}
	if n == 0 {
		return notify.ErrNotFound
	}
	return nil
}

func toChannel(r db.NotificationChannel, err error) (notify.Channel, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return notify.Channel{}, notify.ErrNotFound
	}
	if err != nil {
		return notify.Channel{}, fmt.Errorf("channel: %w", err)
	}
	c := notify.Channel{
		ID: r.ID.Bytes, Owner: r.OwnerID.Bytes, Kind: notify.Kind(r.Kind), Name: r.Name, Secrets: r.Secrets, Enabled: r.Enabled,
		Problem: r.Problem, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if err := json.Unmarshal(r.Settings, &c.Settings); err != nil {
		return notify.Channel{}, fmt.Errorf("channel %s settings: %w", c.ID, err)
	}
	return c, nil
}

// nonZero is nil for a zero value, so it is stored as NULL.
func nonZero[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
