// SPDX-License-Identifier: AGPL-3.0-only

package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// Event is one firing (03 §4).
type Event struct {
	ID      id.ID
	Alert   id.ID
	BarT    int64 // the bar it fired on, Unix ms UTC
	FiredAt int64 // Unix ms UTC
	Values  Values
	Late    bool // on a bar recovered after an outage or a restart (A5)
}

// Owned is an alert with its owner and its evaluation state, as the engine
// loads it; a new alert's state is the zero State.
type Owned struct {
	Owner id.ID
	Alert
	State State
	// Generation counts the times the alert's evaluation started over.
	Generation int32
}

// Commit is what one update of a series changed, written in one transaction
// (07-alerts §2.2, §3).
type Commit struct {
	States  map[id.ID]State
	Events  []Event
	Disable []id.ID // once alerts that fired, and alerts that expired
	At      int64   // Unix ms UTC
	// Generations holds the generation every alert in the commit was
	// evaluated at. What it holds for an alert since deleted, paused or
	// started over is left out, and the rest still committed.
	Generations map[id.ID]int32
}

// Repository stores alerts, their state and their events.
type Repository interface {
	// Alerts returns up to limit of an owner's alerts older than before,
	// or the newest when before is zero, newest first.
	Alerts(ctx context.Context, owner, before id.ID, limit int) ([]Alert, error)
	// Alert returns one, or ErrNotFound.
	Alert(ctx context.Context, owner, alert id.ID) (Alert, error)
	// CreateAlert stores a new alert. A channel that is not the owner's is
	// ErrUnknownChannel, here and in UpdateAlert.
	CreateAlert(ctx context.Context, owner id.ID, a Alert) error
	// UpdateAlert stores a if expected is its stored version, clearing its
	// state when reset. It returns ErrNotFound or ErrVersionMismatch.
	UpdateAlert(ctx context.Context, owner id.ID, a Alert, expected int32, reset bool) error
	// DeleteAlert deletes an alert, its state and its events, or returns
	// ErrNotFound.
	DeleteAlert(ctx context.Context, owner, alert id.ID) error
	// Events returns up to limit of an owner's alert's events older than
	// before, or the newest when before is zero, newest first, or ErrNotFound.
	Events(ctx context.Context, owner, alert, before id.ID, limit int) ([]Event, error)

	// Enabled returns every enabled alert, with its owner and state.
	Enabled(ctx context.Context) ([]Owned, error)
	// OwnedAlert returns an alert with its owner and state, or ErrNotFound.
	OwnedAlert(ctx context.Context, alert id.ID) (Owned, error)
	// Commit writes c in one transaction: the states, each event with an
	// outbox row for the app and each enabled channel of its alert, and the
	// alerts disabled.
	Commit(ctx context.Context, c Commit) error
	// Event returns an event with its alert, or ErrNotFound.
	Event(ctx context.Context, event id.ID) (Owned, Event, error)
}

// Service implements the alert use cases. Alerts are their owner's: another
// user's are ErrNotFound.
type Service struct {
	repo    Repository
	clock   clock.Clock
	changed func(id.ID) // tells the engine an alert changed
}

// NewService returns a Service that calls changed with each alert created,
// changed or deleted.
func NewService(repo Repository, clk clock.Clock, changed func(id.ID)) *Service {
	return &Service{repo: repo, clock: clk, changed: changed}
}

// Validate checks a as Create would, tidying it, without storing it.
func (s *Service) Validate(a *Alert) error { return validate(a, s.clock.Now()) }

// Alerts returns a page of an owner's alerts, newest first.
func (s *Service) Alerts(ctx context.Context, owner, before id.ID, limit int) ([]Alert, error) {
	as, err := s.repo.Alerts(ctx, owner, before, limit)
	if err != nil {
		return nil, fmt.Errorf("alerts: %w", err)
	}
	return as, nil
}

// Alert returns one of an owner's alerts.
func (s *Service) Alert(ctx context.Context, owner, alert id.ID) (Alert, error) {
	a, err := s.repo.Alert(ctx, owner, alert)
	if err != nil {
		return Alert{}, fmt.Errorf("alert: %w", err)
	}
	return a, nil
}

// Create stores a new, enabled alert.
func (s *Service) Create(ctx context.Context, owner id.ID, a Alert) (Alert, error) {
	a.Enabled = true
	return s.Import(ctx, owner, a)
}

// Import creates an alert as Create does, but enabled only if a is, as an
// export archive holds it.
func (s *Service) Import(ctx context.Context, owner id.ID, a Alert) (Alert, error) {
	now := s.clock.Now()
	if err := validate(&a, now); err != nil {
		return Alert{}, err
	}
	a.ID, a.Version, a.CreatedAt, a.UpdatedAt = id.New(now), 1, now.UnixMilli(), now.UnixMilli()
	if err := s.repo.CreateAlert(ctx, owner, a); err != nil {
		return Alert{}, unknownChannel(fmt.Errorf("create alert: %w", err))
	}
	if a.Enabled {
		s.changed(a.ID)
	}
	return a, nil
}

// Update replaces an alert's settings with a's, if expected is its stored
// version. Changing what it evaluates starts its evaluation over.
func (s *Service) Update(ctx context.Context, owner, alert id.ID, expected int32, a Alert) (Alert, error) {
	cur, err := s.Alert(ctx, owner, alert)
	if err != nil {
		return Alert{}, err
	}
	if cur.Version != expected {
		return Alert{}, ErrVersionMismatch
	}
	now := s.clock.Now()
	if err := validate(&a, now); err != nil {
		return Alert{}, err
	}
	a.ID, a.Enabled, a.CreatedAt = cur.ID, cur.Enabled, cur.CreatedAt
	reset := a.Instrument != cur.Instrument || a.TF != cur.TF || a.Policy != cur.Policy || !sameCondition(a.Condition, cur.Condition)
	return s.store(ctx, owner, a, expected, reset)
}

// SetEnabled pauses or resumes an alert. Resuming starts its evaluation over,
// so a value from before the pause cannot make a crossing.
func (s *Service) SetEnabled(ctx context.Context, owner, alert id.ID, enabled bool) (Alert, error) {
	a, err := s.Alert(ctx, owner, alert)
	if err != nil || a.Enabled == enabled {
		return a, err
	}
	if enabled && a.ExpiresAt != 0 && a.ExpiresAt <= s.clock.Now().UnixMilli() {
		return Alert{}, &ValidationError{Field: "body.expiresAt", Message: "has passed; change it to resume the alert"}
	}
	a.Enabled = enabled
	return s.store(ctx, owner, a, a.Version, enabled)
}

func (s *Service) store(ctx context.Context, owner id.ID, a Alert, expected int32, reset bool) (Alert, error) {
	a.Version, a.UpdatedAt = expected+1, s.clock.Now().UnixMilli()
	if err := s.repo.UpdateAlert(ctx, owner, a, expected, reset); err != nil {
		return Alert{}, unknownChannel(fmt.Errorf("update alert: %w", err))
	}
	s.changed(a.ID)
	return a, nil
}

func unknownChannel(err error) error {
	if errors.Is(err, ErrUnknownChannel) {
		return &ValidationError{Field: "body.channels", Message: "has a channel that is not yours"}
	}
	return err
}

// Delete deletes one of an owner's alerts with its history.
func (s *Service) Delete(ctx context.Context, owner, alert id.ID) error {
	if err := s.repo.DeleteAlert(ctx, owner, alert); err != nil {
		return fmt.Errorf("delete alert: %w", err)
	}
	s.changed(alert)
	return nil
}

// Redraw follows a change to drawings of an owner's layout: an alert on a
// drawing in shapes compares with its new shape from then on, starting its
// evaluation over, and one on a drawing whose shape is nil, deleted, is
// deleted too. With shapes nil, as when the layout is deleted, every alert on
// its drawings is deleted.
func (s *Service) Redraw(ctx context.Context, owner, layout id.ID, shapes map[id.ID]*Shape) error {
	for before := (id.ID{}); ; {
		as, err := s.repo.Alerts(ctx, owner, before, redrawPage)
		if err != nil {
			return fmt.Errorf("redraw alerts: %w", err)
		}
		for _, a := range as {
			ref := a.Condition.Drawing
			if ref == nil || ref.Layout != layout {
				continue
			}
			shape, in := shapes[ref.ID]
			switch {
			case shapes != nil && !in:
			case shape == nil:
				err = s.Delete(ctx, owner, a.ID)
			default:
				err = s.redraw(ctx, owner, a, *shape)
			}
			if err != nil && !errors.Is(err, ErrNotFound) {
				return fmt.Errorf("redraw alert %s: %w", a.ID, err)
			}
		}
		if len(as) < redrawPage {
			return nil
		}
		before = as[len(as)-1].ID
	}
}

const (
	redrawPage = 200
	// redrawTries is how many times an alert is redrawn over the user's own
	// edits of it before Redraw gives up and leaves it to Reconcile.
	redrawTries = 3
)

// redraw stores a compared with shape, if that changes it, again on the
// version stored if the user edited it in between.
func (s *Service) redraw(ctx context.Context, owner id.ID, a Alert, shape Shape) error {
	for try := 1; ; try++ {
		c := a.Condition
		if err := c.Draw(shape); err != nil || sameCondition(c, a.Condition) {
			return err
		}
		a.Condition = c
		_, err := s.store(ctx, owner, a, a.Version, true)
		if !errors.Is(err, ErrVersionMismatch) || try == redrawTries {
			return err
		}
		if a, err = s.Alert(ctx, owner, a.ID); err != nil {
			return err
		}
	}
}

// Drawings looks up the drawings alerts are on.
type Drawings interface {
	// Shape returns the shape of an owner's drawing of an instrument on a
	// layout, or ErrNotFound when it or its layout is gone.
	Shape(ctx context.Context, owner, layout, drawing id.ID, instrument string) (Shape, error)
}

// Reconcile brings alerts on drawings in line with the drawings, as Redraw
// would have: those on a drawing since moved compare with its shape, and
// those on one since deleted are deleted. It covers every alert of owner, or
// with owner zero every enabled alert of every owner, and running it again
// changes nothing.
func (s *Service) Reconcile(ctx context.Context, d Drawings, owner id.ID) error {
	var owned []Owned
	if owner == (id.ID{}) {
		as, err := s.repo.Enabled(ctx)
		if err != nil {
			return fmt.Errorf("reconcile alerts: %w", err)
		}
		owned = as
	} else {
		for before := (id.ID{}); ; {
			as, err := s.repo.Alerts(ctx, owner, before, redrawPage)
			if err != nil {
				return fmt.Errorf("reconcile alerts: %w", err)
			}
			for _, a := range as {
				owned = append(owned, Owned{Owner: owner, Alert: a})
			}
			if len(as) < redrawPage {
				break
			}
			before = as[len(as)-1].ID
		}
	}
	for _, o := range owned {
		ref := o.Condition.Drawing
		if ref == nil {
			continue
		}
		shape, err := d.Shape(ctx, o.Owner, ref.Layout, ref.ID, o.Instrument)
		switch {
		case errors.Is(err, ErrNotFound):
			err = s.Delete(ctx, o.Owner, o.ID)
		case err == nil:
			err = s.redraw(ctx, o.Owner, o.Alert, shape)
		}
		if err != nil && !errors.Is(err, ErrNotFound) {
			return fmt.Errorf("reconcile alert %s: %w", o.ID, err)
		}
	}
	return nil
}

// Events returns a page of one of an owner's alert's firings, newest first.
func (s *Service) Events(ctx context.Context, owner, alert, before id.ID, limit int) ([]Event, error) {
	es, err := s.repo.Events(ctx, owner, alert, before, limit)
	if err != nil {
		return nil, fmt.Errorf("alert events: %w", err)
	}
	return es, nil
}

// sameCondition compares conditions by their stored form, in which maps are
// sorted.
func sameCondition(a, b Condition) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ja, jb)
}

// Expired reports whether a has expired at now.
func (a Alert) Expired(now time.Time) bool { return a.ExpiresAt != 0 && a.ExpiresAt <= now.UnixMilli() }

// AppKey is the idempotency key of an event's notification in the app itself;
// a channel's is event:channel (07-alerts §3).
func AppKey(event id.ID) string { return event.String() + ":app" }

// ChannelKey is the idempotency key of an event's delivery to a channel.
func ChannelKey(event, channel id.ID) string { return event.String() + ":" + channel.String() }
