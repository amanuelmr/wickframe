// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
)

var _ alert.Repository = (*Store)(nil)

// lastID lists from the newest when a cursor is zero.
var lastID = id.ID{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}

func cursor(before id.ID) []byte {
	if before == (id.ID{}) {
		before = lastID
	}
	return before[:]
}

// Alerts implements alert.Repository.
func (s *Store) Alerts(ctx context.Context, owner, before id.ID, limit int) ([]alert.Alert, error) {
	rows, err := s.r.ListAlerts(ctx, db.ListAlertsParams{OwnerID: owner[:], Before: cursor(before), PageSize: int64(limit)})
	if err != nil {
		return nil, fmt.Errorf("alerts: %w", err)
	}
	chans, err := s.r.ListOwnerAlertChannels(ctx, owner[:])
	if err != nil {
		return nil, fmt.Errorf("alert channels: %w", err)
	}
	byAlert := map[id.ID][]id.ID{}
	for _, c := range chans {
		byAlert[id.ID(c.AlertID)] = append(byAlert[id.ID(c.AlertID)], id.ID(c.ChannelID))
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
	r, err := s.r.GetAlert(ctx, db.GetAlertParams{ID: a[:], OwnerID: owner[:]})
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
	rows, err := s.r.ListAlertChannels(ctx, a[:])
	if err != nil {
		return nil, fmt.Errorf("alert %s channels: %w", a, err)
	}
	var out []id.ID
	for _, c := range rows {
		out = append(out, id.ID(c))
	}
	return out, nil
}

// setChannels replaces an alert's channels with the owner's channels listed.
func setChannels(ctx context.Context, q *db.Queries, owner id.ID, a alert.Alert) error {
	if err := q.DeleteAlertChannels(ctx, a.ID[:]); err != nil {
		return err
	}
	for _, c := range a.Channels {
		n, err := q.InsertAlertChannel(ctx, db.InsertAlertChannelParams{AlertID: a.ID[:], ChannelID: c[:], OwnerID: owner[:]})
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
			ID: a.ID[:], OwnerID: owner[:], Name: a.Name, InstrumentKey: a.Instrument, Tf: int64(a.TF), Condition: string(cond),
			Policy: string(a.Policy), RearmMs: a.Rearm.Milliseconds(), ExpiresAt: a.ExpiresAt, Enabled: boolInt(a.Enabled),
			Version: int64(a.Version), CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, Message: a.Message,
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
			Name: a.Name, InstrumentKey: a.Instrument, Tf: int64(a.TF), Condition: string(cond), Policy: string(a.Policy),
			RearmMs: a.Rearm.Milliseconds(), ExpiresAt: a.ExpiresAt, Enabled: boolInt(a.Enabled), Version: int64(a.Version),
			UpdatedAt: a.UpdatedAt, ID: a.ID[:], OwnerID: owner[:], Expected: int64(expected), Reset: boolInt(reset), Message: a.Message,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			if exists, err := q.AlertExists(ctx, db.AlertExistsParams{ID: a.ID[:], OwnerID: owner[:]}); err != nil || exists == 0 {
				return cmpErr(err, alert.ErrNotFound)
			}
			return alert.ErrVersionMismatch
		}
		if err := setChannels(ctx, q, owner, a); err != nil {
			return err
		}
		if reset {
			return q.DeleteAlertState(ctx, a.ID[:])
		}
		return nil
	})
}

// DeleteAlert implements alert.Repository.
func (s *Store) DeleteAlert(ctx context.Context, owner, a id.ID) error {
	n, err := s.w.DeleteAlert(ctx, db.DeleteAlertParams{ID: a[:], OwnerID: owner[:]})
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
	if exists, err := s.r.AlertExists(ctx, db.AlertExistsParams{ID: a[:], OwnerID: owner[:]}); err != nil || exists == 0 {
		return nil, cmpErr(err, alert.ErrNotFound)
	}
	rows, err := s.r.ListAlertEvents(ctx, db.ListAlertEventsParams{AlertID: a[:], Before: cursor(before), PageSize: int64(limit)})
	if err != nil {
		return nil, fmt.Errorf("alert events %s: %w", a, err)
	}
	out := make([]alert.Event, len(rows))
	for i, r := range rows {
		out[i] = alert.Event{ID: id.ID(r.ID), Alert: id.ID(r.AlertID), BarT: r.BarT, FiredAt: r.FiredAt, Late: r.Late == 1}
		if err := json.Unmarshal([]byte(r.Vals), &out[i].Values); err != nil {
			return nil, fmt.Errorf("alert event %s: %w", out[i].ID, err)
		}
	}
	return out, nil
}

// Enabled implements alert.Repository.
func (s *Store) Enabled(ctx context.Context) ([]alert.Owned, error) {
	rows, err := s.r.ListEnabledAlerts(ctx)
	if err != nil {
		return nil, fmt.Errorf("enabled alerts: %w", err)
	}
	chans, err := s.r.ListEnabledAlertChannels(ctx)
	if err != nil {
		return nil, fmt.Errorf("enabled alert channels: %w", err)
	}
	byAlert := map[id.ID][]id.ID{}
	for _, c := range chans {
		byAlert[id.ID(c.AlertID)] = append(byAlert[id.ID(c.AlertID)], id.ID(c.ChannelID))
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
	r, err := s.r.GetOwnedAlert(ctx, a[:])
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
	r, err := s.r.GetAlertEvent(ctx, e[:])
	if err != nil {
		return alert.Owned{}, alert.Event{}, fmt.Errorf("alert event %s: %w", e, noAlert(err))
	}
	o, err := toOwned(db.Alert{
		ID: r.AlertID, OwnerID: r.OwnerID, Name: r.Name, InstrumentKey: r.InstrumentKey, Tf: r.Tf, Condition: r.Condition, Policy: r.Policy,
		RearmMs: r.RearmMs, ExpiresAt: r.ExpiresAt, Enabled: r.Enabled, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Generation: r.Generation, Message: r.Message,
	}, sql.NullString{})
	if err != nil {
		return alert.Owned{}, alert.Event{}, err
	}
	if o.Channels, err = s.alertChannels(ctx, o.ID); err != nil {
		return alert.Owned{}, alert.Event{}, err
	}
	ev := alert.Event{ID: id.ID(r.ID), Alert: id.ID(r.AlertID), BarT: r.BarT, FiredAt: r.FiredAt, Late: r.Late == 1}
	if err := json.Unmarshal([]byte(r.Vals), &ev.Values); err != nil {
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
			g, err := q.LiveAlertGeneration(ctx, a[:])
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return false, err
			}
			want, ok := c.Generations[a]
			live[a] = err == nil && ok && int64(want) == g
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
			if err := q.UpsertAlertState(ctx, db.UpsertAlertStateParams{AlertID: a[:], State: string(b), UpdatedAt: c.At}); err != nil {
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
				ID: e.ID[:], AlertID: e.Alert[:], BarT: e.BarT, FiredAt: e.FiredAt, Vals: string(vals), Late: boolInt(e.Late),
			})
			if err != nil {
				return err
			}
			out := id.New(time.UnixMilli(e.FiredAt))
			if err := q.InsertOutbox(ctx, db.InsertOutboxParams{ID: out[:], EventID: e.ID[:], IdempotencyKey: alert.AppKey(e.ID), At: c.At}); err != nil {
				return err
			}
			chans, err := q.ListNotifiedChannels(ctx, e.Alert[:])
			if err != nil {
				return err
			}
			for _, ch := range chans {
				out := id.New(time.UnixMilli(e.FiredAt))
				err := q.InsertChannelOutbox(ctx, db.InsertChannelOutboxParams{
					ID: out[:], EventID: e.ID[:], ChannelID: ch, IdempotencyKey: alert.ChannelKey(e.ID, id.ID(ch)), At: c.At,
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
			if err := q.DisableAlert(ctx, db.DisableAlertParams{UpdatedAt: c.At, ID: a[:]}); err != nil {
				return err
			}
		}
		return nil
	})
}

func toAlert(r db.Alert) (alert.Alert, error) {
	a := alert.Alert{
		ID: id.ID(r.ID), Name: r.Name, Instrument: r.InstrumentKey, TF: marketdata.Timeframe(r.Tf), Policy: alert.Policy(r.Policy), //nolint:gosec // stored from a Timeframe
		Rearm: time.Duration(r.RearmMs) * time.Millisecond, ExpiresAt: r.ExpiresAt, Enabled: r.Enabled == 1,
		Version: int32(r.Version), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Message: r.Message, //nolint:gosec // stored from an int32
	}
	if err := json.Unmarshal([]byte(r.Condition), &a.Condition); err != nil {
		return alert.Alert{}, fmt.Errorf("alert %s condition: %w", a.ID, err)
	}
	return a, nil
}

func toOwned(r db.Alert, state sql.NullString) (alert.Owned, error) {
	a, err := toAlert(r)
	if err != nil {
		return alert.Owned{}, err
	}
	o := alert.Owned{Owner: id.ID(r.OwnerID), Alert: a, Generation: int32(r.Generation)} //nolint:gosec // a count of resets
	if state.Valid {
		if err := json.Unmarshal([]byte(state.String), &o.State); err != nil {
			return alert.Owned{}, fmt.Errorf("alert %s state: %w", a.ID, err)
		}
	}
	return o, nil
}

func noAlert(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return alert.ErrNotFound
	}
	return err
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
