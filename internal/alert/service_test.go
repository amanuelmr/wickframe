// SPDX-License-Identifier: AGPL-3.0-only

package alert_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// memRepo keeps alerts and states in memory: just what the service uses;
// storetest checks the real stores.
type memRepo struct {
	alerts map[id.ID]alert.Owned
}

func (m *memRepo) Alerts(context.Context, id.ID, id.ID, int) ([]alert.Alert, error) { return nil, nil }

func (m *memRepo) Alert(_ context.Context, owner, a id.ID) (alert.Alert, error) {
	o, ok := m.alerts[a]
	if !ok || o.Owner != owner {
		return alert.Alert{}, alert.ErrNotFound
	}
	return o.Alert, nil
}

func (m *memRepo) CreateAlert(_ context.Context, owner id.ID, a alert.Alert) error {
	m.alerts[a.ID] = alert.Owned{Owner: owner, Alert: a}
	return nil
}

func (m *memRepo) UpdateAlert(_ context.Context, owner id.ID, a alert.Alert, expected int32, reset bool) error {
	o, ok := m.alerts[a.ID]
	switch {
	case !ok || o.Owner != owner:
		return alert.ErrNotFound
	case o.Version != expected:
		return alert.ErrVersionMismatch
	}
	o.Alert = a
	if reset {
		o.State = alert.State{}
	}
	m.alerts[a.ID] = o
	return nil
}

func (m *memRepo) DeleteAlert(_ context.Context, owner, a id.ID) error {
	if o, ok := m.alerts[a]; !ok || o.Owner != owner {
		return alert.ErrNotFound
	}
	delete(m.alerts, a)
	return nil
}

func (m *memRepo) Events(context.Context, id.ID, id.ID, id.ID, int) ([]alert.Event, error) {
	return nil, nil
}

func (m *memRepo) Enabled(context.Context) ([]alert.Owned, error) { return nil, nil }

func (m *memRepo) OwnedAlert(_ context.Context, a id.ID) (alert.Owned, error) {
	o, ok := m.alerts[a]
	if !ok {
		return alert.Owned{}, alert.ErrNotFound
	}
	return o, nil
}

func (m *memRepo) Commit(_ context.Context, c alert.Commit) error {
	for a, st := range c.States {
		o := m.alerts[a]
		o.State = st
		m.alerts[a] = o
	}
	return nil
}

func newService(t *testing.T) (*alert.Service, *memRepo, *clock.Fake, *[]id.ID) {
	t.Helper()
	store := &memRepo{alerts: map[id.ID]alert.Owned{}}
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	var changed []id.ID
	return alert.NewService(store, clk, func(a id.ID) { changed = append(changed, a) }), store, clk, &changed
}

func priceAbove(level float64) alert.Alert {
	return alert.Alert{
		Name: "above", Instrument: "fake:DEMO", TF: marketdata.TF1m, Policy: alert.OncePerBar,
		Condition: alert.Condition{Op: alert.CrossesAbove, A: alert.Operand{Kind: alert.Price}, B: &alert.Operand{Kind: alert.Value, Value: level}},
	}
}

func TestChangesTellTheEngineAndRestartEvaluationOnlyWhenTheyMust(t *testing.T) {
	s, store, clk, changed := newService(t)
	owner := id.New(clk.Now())
	a, err := s.Create(t.Context(), owner, priceAbove(100))
	if err != nil {
		t.Fatal(err)
	}
	if !a.Enabled || a.Version != 1 {
		t.Errorf("created alert = %+v, want enabled at version 1", a)
	}
	started := alert.State{Started: true, Armed: true}
	commit := func() {
		t.Helper()
		if err := store.Commit(t.Context(), alert.Commit{States: map[id.ID]alert.State{a.ID: started}, At: 1}); err != nil {
			t.Fatal(err)
		}
	}
	stateKept := func() bool {
		t.Helper()
		o, err := store.OwnedAlert(t.Context(), a.ID)
		if err != nil {
			t.Fatal(err)
		}
		return o.State.Started
	}

	commit()
	renamed := priceAbove(100)
	renamed.Name = "renamed"
	if a, err = s.Update(t.Context(), owner, a.ID, a.Version, renamed); err != nil {
		t.Fatal(err)
	}
	if !stateKept() {
		t.Error("renaming reset the evaluation")
	}
	if a, err = s.Update(t.Context(), owner, a.ID, a.Version, priceAbove(101)); err != nil {
		t.Fatal(err)
	}
	if stateKept() {
		t.Error("a new level kept the old evaluation")
	}
	if _, err := s.Update(t.Context(), owner, a.ID, a.Version-1, priceAbove(102)); !errors.Is(err, alert.ErrVersionMismatch) {
		t.Errorf("an update at a stale version = %v, want ErrVersionMismatch", err)
	}

	commit()
	if a, err = s.SetEnabled(t.Context(), owner, a.ID, false); err != nil || a.Enabled {
		t.Fatalf("pause = %+v, %v", a, err)
	}
	if !stateKept() {
		t.Error("pausing reset the evaluation")
	}
	if a, err = s.SetEnabled(t.Context(), owner, a.ID, true); err != nil || !a.Enabled {
		t.Fatalf("resume = %+v, %v", a, err)
	}
	if stateKept() {
		t.Error("resuming kept the evaluation from before the pause")
	}
	if err := s.Delete(t.Context(), owner, a.ID); err != nil {
		t.Fatal(err)
	}
	if want := slices.Repeat([]id.ID{a.ID}, 6); !slices.Equal(*changed, want) {
		t.Errorf("the engine was told of %d changes, want the 6", len(*changed))
	}
	if _, err := s.Alert(t.Context(), owner, a.ID); !errors.Is(err, alert.ErrNotFound) {
		t.Errorf("a deleted alert = %v, want ErrNotFound", err)
	}
}

func TestAnExpiredAlertResumesOnlyWithANewExpiry(t *testing.T) {
	s, _, clk, _ := newService(t)
	owner := id.New(clk.Now())
	in := priceAbove(100)
	in.ExpiresAt = clk.Now().Add(time.Hour).UnixMilli()
	a, err := s.Create(t.Context(), owner, in)
	if err != nil {
		t.Fatal(err)
	}
	if a, err = s.SetEnabled(t.Context(), owner, a.ID, false); err != nil {
		t.Fatal(err)
	}
	clk.Advance(2 * time.Hour)
	var v *alert.ValidationError
	if _, err := s.SetEnabled(t.Context(), owner, a.ID, true); !errors.As(err, &v) || v.Field != "body.expiresAt" {
		t.Errorf("resuming an expired alert = %v, want a body.expiresAt ValidationError", err)
	}
	in.ExpiresAt = clk.Now().Add(time.Hour).UnixMilli()
	if a, err = s.Update(t.Context(), owner, a.ID, a.Version, in); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetEnabled(t.Context(), owner, a.ID, true); err != nil {
		t.Errorf("resuming with a new expiry = %v", err)
	}
}
