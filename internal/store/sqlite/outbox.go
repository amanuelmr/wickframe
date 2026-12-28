// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
)

var _ notify.Repository = (*Store)(nil)

// Claim implements notify.Outbox.
func (s *Store) Claim(ctx context.Context, now, until int64, limit int) ([]notify.Delivery, error) {
	rows, err := s.w.ClaimOutbox(ctx, db.ClaimOutboxParams{Until: until, Now: now, PageSize: int64(limit)})
	if err != nil {
		return nil, fmt.Errorf("claim outbox: %w", err)
	}
	out := make([]notify.Delivery, len(rows))
	for i, r := range rows {
		out[i] = notify.Delivery{ID: id.ID(r.ID), Key: r.IdempotencyKey, Attempts: int32(r.Attempts)} //nolint:gosec // a count of attempts
		if r.EventID != nil {
			out[i].Event = id.ID(r.EventID)
		}
		if r.SystemEventID != nil {
			out[i].SystemEvent = id.ID(r.SystemEventID)
		}
		if r.ChannelID != nil {
			out[i].Channel = id.ID(r.ChannelID)
		}
	}
	return out, nil
}

// Backlog implements notify.Repository.
func (s *Store) Backlog(ctx context.Context) (pending, failed int64, err error) {
	rows, err := s.r.CountOutbox(ctx)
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
	r, err := s.r.GetSystemEvent(ctx, event[:])
	if errors.Is(err, sql.ErrNoRows) {
		return notify.Event{}, notify.ErrNotFound
	}
	if err != nil {
		return notify.Event{}, fmt.Errorf("event %s: %w", event, err)
	}
	ev := notify.Event{ID: id.ID(r.ID), Type: r.Type, At: r.CreatedAt}
	var payload any = &ev.Source
	if strings.HasPrefix(ev.Type, notify.AuthPrefix) {
		ev.Auth = &notify.AuthEvent{}
		payload = ev.Auth
	}
	if err := json.Unmarshal([]byte(r.Data), payload); err != nil {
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
		if err := q.InsertSystemEvent(ctx, db.InsertSystemEventParams{ID: ev.ID[:], Type: ev.Type, Data: string(data), CreatedAt: ev.At}); err != nil {
			return err
		}
		for _, d := range deliveries {
			err := q.InsertSystemOutbox(ctx, db.InsertSystemOutboxParams{ID: d.ID[:], SystemEventID: ev.ID[:], ChannelID: d.Channel[:], IdempotencyKey: d.Key, At: ev.At})
			if err != nil {
				return err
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
	rows, err := s.r.ListEnabledChannels(ctx, string(kind))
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
			ID: a.ID[:], OutboxID: a.Delivery[:], At: a.At, DurationMs: int64(a.DurationMS), Result: string(a.Result),
			HttpStatus: sql.NullInt64{Int64: int64(a.HTTPStatus), Valid: a.HTTPStatus != 0}, Error: sql.NullString{String: a.Error, Valid: a.Error != ""},
		})
		if err != nil {
			return err
		}
		err = q.FinishOutbox(ctx, db.FinishOutboxParams{
			Status: string(f.Status), NextAttemptAt: f.NextAt, LastError: sql.NullString{String: a.Error, Valid: a.Error != ""}, At: a.At, ID: a.Delivery[:],
		})
		if err != nil || f.Problem == nil || f.Channel == (id.ID{}) {
			return err
		}
		return q.SetChannelProblem(ctx, db.SetChannelProblemParams{Problem: *f.Problem, ID: f.Channel[:]})
	})
	if err != nil {
		return fmt.Errorf("finish delivery %s: %w", a.Delivery, err)
	}
	return nil
}

// Deliveries implements notify.Repository.
func (s *Store) Deliveries(ctx context.Context, owner id.ID, status notify.Status, alert, before id.ID, limit int) ([]notify.DeliveryView, error) {
	rows, err := s.r.ListDeliveries(ctx, db.ListDeliveriesParams{OwnerID: owner[:], Before: cursor(before), Status: string(status), Alert: alertFilter(alert), PageSize: int64(limit)})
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
	r, err := s.r.GetDelivery(ctx, db.GetDeliveryParams{ID: d[:], OwnerID: owner[:]})
	if errors.Is(err, sql.ErrNoRows) {
		return notify.DeliveryView{}, nil, notify.ErrNotFound
	}
	if err != nil {
		return notify.DeliveryView{}, nil, fmt.Errorf("delivery %s: %w", d, err)
	}
	rows, err := s.r.ListAttempts(ctx, d[:])
	if err != nil {
		return notify.DeliveryView{}, nil, fmt.Errorf("delivery %s attempts: %w", d, err)
	}
	as := make([]notify.Attempt, len(rows))
	for i, a := range rows {
		as[i] = notify.Attempt{
			ID: id.ID(a.ID), Delivery: id.ID(a.OutboxID), At: a.At, DurationMS: int32(a.DurationMs), Result: notify.Result(a.Result), //nolint:gosec // stored from an int32
			HTTPStatus: int32(a.HttpStatus.Int64), Error: a.Error.String, //nolint:gosec // stored from an int32
		}
	}
	return toDelivery(r), as, nil
}

// RetryDelivery implements notify.Repository.
func (s *Store) RetryDelivery(ctx context.Context, owner, d id.ID, now int64) error {
	n, err := s.w.RetryDelivery(ctx, db.RetryDeliveryParams{Now: now, ID: d[:], OwnerID: owner[:]})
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
		ID: id.ID(r.ID), Event: id.ID(r.EventID), Type: r.EventType, Alert: optionalID(r.AlertID), AlertName: r.AlertName, Channel: id.ID(r.ChannelID),
		ChannelName: r.ChannelName, Kind: notify.Kind(r.Kind), Status: notify.Status(r.Status), Attempts: int32(r.Attempts), //nolint:gosec // a count of attempts
		NextAt: r.NextAttemptAt, LastError: r.LastError, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// CreateChannel implements notify.Repository.
func (s *Store) CreateChannel(ctx context.Context, c notify.Channel) error {
	settings, err := json.Marshal(c.Settings)
	if err != nil {
		return fmt.Errorf("create channel: %w", err)
	}
	err = s.w.InsertChannel(ctx, db.InsertChannelParams{
		ID: c.ID[:], OwnerID: c.Owner[:], Kind: string(c.Kind), Name: c.Name, Settings: string(settings), Secrets: c.Secrets,
		Enabled: boolInt(c.Enabled), Problem: c.Problem, Version: int64(c.Version), CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("create channel %s: %w", c.ID, err)
	}
	return nil
}

// Channel implements notify.Repository.
func (s *Store) Channel(ctx context.Context, owner, c id.ID) (notify.Channel, error) {
	r, err := s.r.GetChannel(ctx, db.GetChannelParams{ID: c[:], OwnerID: owner[:]})
	return toChannel(r, err)
}

// ChannelByID implements notify.Repository.
func (s *Store) ChannelByID(ctx context.Context, c id.ID) (notify.Channel, error) {
	r, err := s.r.GetChannelByID(ctx, c[:])
	return toChannel(r, err)
}

// Channels implements notify.Repository.
func (s *Store) Channels(ctx context.Context, owner id.ID) ([]notify.Channel, error) {
	rows, err := s.r.ListChannels(ctx, owner[:])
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
			Name: c.Name, Settings: string(settings), Secrets: c.Secrets, Enabled: boolInt(c.Enabled), Version: int64(c.Version),
			UpdatedAt: c.UpdatedAt, ID: c.ID[:], OwnerID: c.Owner[:], Expected: int64(expected),
		})
		if err != nil || n > 0 {
			return err
		}
		if exists, err := q.ChannelExists(ctx, db.ChannelExistsParams{ID: c.ID[:], OwnerID: c.Owner[:]}); err != nil || exists == 0 {
			return cmpErr(err, notify.ErrNotFound)
		}
		return notify.ErrVersionMismatch
	})
}

// DeleteChannel implements notify.Repository.
func (s *Store) DeleteChannel(ctx context.Context, owner, c id.ID) error {
	n, err := s.w.DeleteChannel(ctx, db.DeleteChannelParams{ID: c[:], OwnerID: owner[:]})
	if err != nil {
		return fmt.Errorf("delete channel %s: %w", c, err)
	}
	if n == 0 {
		return notify.ErrNotFound
	}
	return nil
}

func toChannel(r db.NotificationChannel, err error) (notify.Channel, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return notify.Channel{}, notify.ErrNotFound
	}
	if err != nil {
		return notify.Channel{}, fmt.Errorf("channel: %w", err)
	}
	c := notify.Channel{
		ID: id.ID(r.ID), Owner: id.ID(r.OwnerID), Kind: notify.Kind(r.Kind), Name: r.Name, Secrets: r.Secrets, Enabled: r.Enabled == 1,
		Problem: r.Problem, Version: int32(r.Version), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, //nolint:gosec // stored from an int32
	}
	if err := json.Unmarshal([]byte(r.Settings), &c.Settings); err != nil {
		return notify.Channel{}, fmt.Errorf("channel %s settings: %w", c.ID, err)
	}
	return c, nil
}

// optionalID is the zero ID for NULL.
func optionalID(b []byte) id.ID {
	if b == nil {
		return id.ID{}
	}
	return id.ID(b)
}

// alertFilter is NULL, matching every alert, for the zero ID.
func alertFilter(a id.ID) any {
	if a == (id.ID{}) {
		return nil
	}
	return a[:]
}
