// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/postgres/db"
)

var _ alert.Repository = (*Store)(nil)

// lastID lists from the newest when a cursor is zero.
var lastID = id.ID{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}

func cursor(before id.ID) pgtype.UUID {
	if before == (id.ID{}) {
		before = lastID
	}
	return uuid(before)
}

// Alerts implements alert.Repository.
func (s *Store) Alerts(ctx context.Context, owner, before id.ID, limit int) ([]alert.Alert, error) {
	rows, err := s.q.ListAlerts(ctx, db.ListAlertsParams{OwnerID: uuid(owner), Before: cursor(before), PageSize: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("alerts: %w", err)
	}
	chans, err := s.q.ListOwnerAlertChannels(ctx, uuid(owner))
	if err != nil {
		return nil, fmt.Errorf("alert channels: %w", err)
	}
	byAlert := map[id.ID][]id.ID{}
	for _, c := range chans {
		byAlert[c.AlertID.Bytes] = append(byAlert[c.AlertID.Bytes], c.ChannelID.Bytes)
	}
	out := make([]alert.Alert, len(rows))
	for i, r := range rows {
		if out[i], err = toAlert(db.Alert{
			ID: r.ID, Name: r.Name, InstrumentKey: r.InstrumentKey, Tf: r.Tf, Condition: r.Condition, Policy: r.Policy,
			RearmMs: r.RearmMs, ExpiresAt: r.ExpiresAt, Enabled: r.Enabled, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
			Message: r.Message,
		}); err != nil {
			return nil, err
		}
		out[i].Channels = byAlert[out[i].ID]
	}
	return out, nil
}

// Alert implements alert.Repository.
func (s *Store) Alert(ctx context.Context, owner, a id.ID) (alert.Alert, error) {
	r, err := s.q.GetAlert(ctx, db.GetAlertParams{ID: uuid(a), OwnerID: uuid(owner)})
	if err != nil {
		return alert.Alert{}, fmt.Errorf("alert %s: %w", a, noAlert(err))
	}
	out, err := toAlert(db.Alert{
		ID: r.ID, Name: r.Name, InstrumentKey: r.InstrumentKey, Tf: r.Tf, Condition: r.Condition, Policy: r.Policy,
		RearmMs: r.RearmMs, ExpiresAt: r.ExpiresAt, Enabled: r.Enabled, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Message: r.Message,
	})
	if err != nil {
		return alert.Alert{}, err
	}
	out.Channels, err = s.alertChannels(ctx, out.ID)
	return out, err
}

func (s *Store) alertChannels(ctx context.Context, a id.ID) ([]id.ID, error) {
	rows, err := s.q.ListAlertChannels(ctx, uuid(a))
	if err != nil {
		return nil, fmt.Errorf("alert %s channels: %w", a, err)
	}
	var out []id.ID
	for _, c := range rows {
		out = append(out, c.Bytes)
	}
	return out, nil
}

// setChannels replaces an alert's channels with the owner's channels listed.
func setChannels(ctx context.Context, q *db.Queries, owner id.ID, a alert.Alert) error {
	if err := q.DeleteAlertChannels(ctx, uuid(a.ID)); err != nil {
		return err
	}
	for _, c := range a.Channels {
		n, err := q.InsertAlertChannel(ctx, db.InsertAlertChannelParams{AlertID: uuid(a.ID), ChannelID: uuid(c), OwnerID: uuid(owner)})
		if err != nil {
			return err
		}
		if n == 0 {
			return alert.ErrUnknownChannel
		}
	}
	return nil
}

// CreateAlert implements alert.Repository.
func (s *Store) CreateAlert(ctx context.Context, owner id.ID, a alert.Alert) error {
	cond, err := json.Marshal(a.Condition)
	if err != nil {
		return fmt.Errorf("create alert: %w", err)
	}
	err = s.inTx(ctx, func(q *db.Queries) error {
		err := q.InsertAlert(ctx, db.InsertAlertParams{
			ID: uuid(a.ID), OwnerID: uuid(owner), Name: a.Name, InstrumentKey: a.Instrument, Tf: int16(a.TF), Condition: cond,
			Policy: string(a.Policy), RearmMs: a.Rearm.Milliseconds(), ExpiresAt: a.ExpiresAt, Enabled: a.Enabled,
			Version: a.Version, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, Message: a.Message,
		})
		if err != nil {
			return err
		}
		return setChannels(ctx, q, owner, a)
	})
	if err != nil {
		return fmt.Errorf("create alert %s: %w", a.ID, err)
	}
	return nil
}

// UpdateAlert implements alert.Repository.
func (s *Store) UpdateAlert(ctx context.Context, owner id.ID, a alert.Alert, expected int32, reset bool) error {
	cond, err := json.Marshal(a.Condition)
	if err != nil {
		return fmt.Errorf("update alert: %w", err)
	}
	return s.inTx(ctx, func(q *db.Queries) error {
		n, err := q.UpdateAlert(ctx, db.UpdateAlertParams{
			Name: a.Name, InstrumentKey: a.Instrument, Tf: int16(a.TF), Condition: cond, Policy: string(a.Policy),
			RearmMs: a.Rearm.Milliseconds(), ExpiresAt: a.ExpiresAt, Enabled: a.Enabled, Version: a.Version,
			UpdatedAt: a.UpdatedAt, ID: uuid(a.ID), OwnerID: uuid(owner), Expected: expected, Reset: resetInt(reset), Message: a.Message,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			if exists, err := q.AlertExists(ctx, db.AlertExistsParams{ID: uuid(a.ID), OwnerID: uuid(owner)}); err != nil || exists == 0 {
				return cmpErr(err, alert.ErrNotFound)
			}
			return alert.ErrVersionMismatch
		}
		if err := setChannels(ctx, q, owner, a); err != nil {
			return err
		}
		if reset {
			return q.DeleteAlertState(ctx, uuid(a.ID))
		}
		return nil
	})
}

// DeleteAlert implements alert.Repository.
func (s *Store) DeleteAlert(ctx context.Context, owner, a id.ID) error {
	n, err := s.q.DeleteAlert(ctx, db.DeleteAlertParams{ID: uuid(a), OwnerID: uuid(owner)})
	if err != nil {
		return fmt.Errorf("delete alert %s: %w", a, err)
	}
	if n == 0 {
		return alert.ErrNotFound
	}
	return nil
}

// Events implements alert.Repository.
func (s *Store) Events(ctx context.Context, owner, a, before id.ID, limit int) ([]alert.Event, error) {
	if exists, err := s.q.AlertExists(ctx, db.AlertExistsParams{ID: uuid(a), OwnerID: uuid(owner)}); err != nil || exists == 0 {
		return nil, cmpErr(err, alert.ErrNotFound)
	}
	rows, err := s.q.ListAlertEvents(ctx, db.ListAlertEventsParams{AlertID: uuid(a), Before: cursor(before), PageSize: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("alert events %s: %w", a, err)
	}
	out := make([]alert.Event, len(rows))
	for i, r := range rows {
		out[i] = alert.Event{ID: r.ID.Bytes, Alert: r.AlertID.Bytes, BarT: r.BarT, FiredAt: r.FiredAt, Late: r.Late}
		if err := json.Unmarshal(r.Vals, &out[i].Values); err != nil {
			return nil, fmt.Errorf("alert event %s: %w", out[i].ID, err)
		}
	}
	return out, nil
}

// Enabled implements alert.Repository.
func (s *Store) Enabled(ctx context.Context) ([]alert.Owned, error) {
	rows, err := s.q.ListEnabledAlerts(ctx)
	if err != nil {
		return nil, fmt.Errorf("enabled alerts: %w", err)
	}
	chans, err := s.q.ListEnabledAlertChannels(ctx)
	if err != nil {
		return nil, fmt.Errorf("enabled alert channels: %w", err)
	}
	byAlert := map[id.ID][]id.ID{}
	for _, c := range chans {
		byAlert[c.AlertID.Bytes] = append(byAlert[c.AlertID.Bytes], c.ChannelID.Bytes)
	}
	out := make([]alert.Owned, len(rows))
	for i, r := range rows {
		if out[i], err = toOwned(db.Alert{
			ID: r.ID, OwnerID: r.OwnerID, Name: r.Name, InstrumentKey: r.InstrumentKey, Tf: r.Tf, Condition: r.Condition, Policy: r.Policy,
			RearmMs: r.RearmMs, ExpiresAt: r.ExpiresAt, Enabled: r.Enabled, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
			Generation: r.Generation, Message: r.Message,
		}, r.State); err != nil {
			return nil, err
		}
		out[i].Channels = byAlert[out[i].ID]
	}
	return out, nil
}

// OwnedAlert implements alert.Repository.
func (s *Store) OwnedAlert(ctx context.Context, a id.ID) (alert.Owned, error) {
	r, err := s.q.GetOwnedAlert(ctx, uuid(a))
	if err != nil {
		return alert.Owned{}, fmt.Errorf("alert %s: %w", a, noAlert(err))
	}
	o, err := toOwned(db.Alert{
		ID: r.ID, OwnerID: r.OwnerID, Name: r.Name, InstrumentKey: r.InstrumentKey, Tf: r.Tf, Condition: r.Condition, Policy: r.Policy,
		RearmMs: r.RearmMs, ExpiresAt: r.ExpiresAt, Enabled: r.Enabled, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Generation: r.Generation, Message: r.Message,
	}, r.State)
	if err != nil {
		return alert.Owned{}, err
	}
	o.Channels, err = s.alertChannels(ctx, a)
	return o, err
}

// Event implements alert.Repository.
func (s *Store) Event(ctx context.Context, e id.ID) (alert.Owned, alert.Event, error) {
	r, err := s.q.GetAlertEvent(ctx, uuid(e))
	if err != nil {
		return alert.Owned{}, alert.Event{}, fmt.Errorf("alert event %s: %w", e, noAlert(err))
	}
	o, err := toOwned(db.Alert{
		ID: r.AlertID, OwnerID: r.OwnerID, Name: r.Name, InstrumentKey: r.InstrumentKey, Tf: r.Tf, Condition: r.Condition, Policy: r.Policy,
		RearmMs: r.RearmMs, ExpiresAt: r.ExpiresAt, Enabled: r.Enabled, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Generation: r.Generation, Message: r.Message,
	}, nil)
	if err != nil {
		return alert.Owned{}, alert.Event{}, err
	}
	if o.Channels, err = s.alertChannels(ctx, o.ID); err != nil {
		return alert.Owned{}, alert.Event{}, err
	}
	ev := alert.Event{ID: r.ID.Bytes, Alert: r.AlertID.Bytes, BarT: r.BarT, FiredAt: r.FiredAt, Late: r.Late}
	if err := json.Unmarshal(r.Vals, &ev.Values); err != nil {
		return alert.Owned{}, alert.Event{}, fmt.Errorf("alert event %s: %w", e, err)
	}
	return o, ev, nil
}

// Commit implements alert.Repository.
func (s *Store) Commit(ctx context.Context, c alert.Commit) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		live := map[id.ID]bool{}
		check := func(a id.ID) (bool, error) {
			if ok, seen := live[a]; seen {
				return ok, nil
			}
			g, err := q.LiveAlertGeneration(ctx, uuid(a))
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return false, err
			}
			want, ok := c.Generations[a]
			live[a] = err == nil && ok && want == g
			return live[a], nil
		}
		for a, st := range c.States {
			if ok, err := check(a); err != nil || !ok {
				if err != nil {
					return err
				}
				continue
			}
			b, err := json.Marshal(st)
			if err != nil {
				return err
			}
			if err := q.UpsertAlertState(ctx, db.UpsertAlertStateParams{AlertID: uuid(a), State: b, UpdatedAt: c.At}); err != nil {
				return err
			}
		}
		for _, e := range c.Events {
			if ok, err := check(e.Alert); err != nil || !ok {
				if err != nil {
					return err
				}
				continue
			}
			vals, err := json.Marshal(e.Values)
			if err != nil {
				return err
			}
			err = q.InsertAlertEvent(ctx, db.InsertAlertEventParams{
				ID: uuid(e.ID), AlertID: uuid(e.Alert), BarT: e.BarT, FiredAt: e.FiredAt, Vals: vals, Late: e.Late,
			})
			if err != nil {
				return err
			}
			out := id.New(time.UnixMilli(e.FiredAt))
			if err := q.InsertOutbox(ctx, db.InsertOutboxParams{ID: uuid(out), EventID: uuid(e.ID), IdempotencyKey: alert.AppKey(e.ID), At: c.At}); err != nil {
				return err
			}
			chans, err := q.ListNotifiedChannels(ctx, uuid(e.Alert))
			if err != nil {
				return err
			}
			for _, ch := range chans {
				out := id.New(time.UnixMilli(e.FiredAt))
				err := q.InsertChannelOutbox(ctx, db.InsertChannelOutboxParams{
					ID: uuid(out), EventID: uuid(e.ID), ChannelID: ch, IdempotencyKey: alert.ChannelKey(e.ID, ch.Bytes), At: c.At,
				})
				if err != nil {
					return err
				}
			}
		}
		for _, a := range c.Disable {
			if ok, err := check(a); err != nil || !ok {
				if err != nil {
					return err
				}
				continue
			}
			if err := q.DisableAlert(ctx, db.DisableAlertParams{UpdatedAt: c.At, ID: uuid(a)}); err != nil {
				return err
			}
		}
		return nil
	})
}

func toAlert(r db.Alert) (alert.Alert, error) {
	a := alert.Alert{
		ID: r.ID.Bytes, Name: r.Name, Instrument: r.InstrumentKey, TF: marketdata.Timeframe(r.Tf), Policy: alert.Policy(r.Policy),
		Rearm: time.Duration(r.RearmMs) * time.Millisecond, ExpiresAt: r.ExpiresAt, Enabled: r.Enabled,
		Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Message: r.Message,
	}
	if err := json.Unmarshal(r.Condition, &a.Condition); err != nil {
		return alert.Alert{}, fmt.Errorf("alert %s condition: %w", a.ID, err)
	}
	return a, nil
}

func toOwned(r db.Alert, state []byte) (alert.Owned, error) {
	a, err := toAlert(r)
	if err != nil {
		return alert.Owned{}, err
	}
	o := alert.Owned{Owner: r.OwnerID.Bytes, Alert: a, Generation: r.Generation}
	if state != nil {
		if err := json.Unmarshal(state, &o.State); err != nil {
			return alert.Owned{}, fmt.Errorf("alert %s state: %w", a.ID, err)
		}
	}
	return o, nil
}

func resetInt(reset bool) int32 {
	if reset {
		return 1
	}
	return 0
}

func noAlert(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return alert.ErrNotFound
	}
	return err
}
