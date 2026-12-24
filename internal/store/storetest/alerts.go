// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// TestAlerts runs the alert.Repository contract. newRepo must return an
// empty, migrated store each time it is called.
func TestAlerts(t *testing.T, newRepo func(t *testing.T) alert.Repository) {
	owner, stranger := id.New(time.UnixMilli(T0)), id.New(time.UnixMilli(T0))
	n := int64(0)
	newAlert := func(name string) alert.Alert {
		n++
		return alert.Alert{
			ID: id.New(time.UnixMilli(T0 + n)), Name: name, Instrument: "fake:DEMO", TF: marketdata.TF1h, Policy: alert.EveryTime,
			Rearm: time.Minute, ExpiresAt: T0 + 86_400_000, Enabled: true, Version: 1, CreatedAt: T0, UpdatedAt: T0,
			Condition: alert.Condition{
				Op: alert.CrossesAbove,
				A:  alert.Operand{Kind: alert.Indicator, Indicator: "rsi", Params: map[string]any{"length": float64(14)}, Output: "rsi"},
				B:  &alert.Operand{Kind: alert.Value, Value: 70},
			},
		}
	}
	create := func(t *testing.T, repo alert.Repository, who id.ID, a alert.Alert) alert.Alert {
		t.Helper()
		if err := repo.CreateAlert(t.Context(), who, a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	nan := cmp.Comparer(func(a, b alert.Num) bool { return a == b || math.IsNaN(float64(a)) && math.IsNaN(float64(b)) }) // NaN is not available
	state := alert.State{LastClosedT: T0, HaveClosed: true, PrevTick: alert.Values{A: 71, B: 70, Upper: alert.NA, Ref: alert.NA}, HavePrevTick: true, Armed: true, Started: true}

	t.Run("round trips every field and lists an owner's newest first", func(t *testing.T) {
		repo := newRepo(t)
		first, second, third := create(t, repo, owner, newAlert("a")), create(t, repo, owner, newAlert("b")), create(t, repo, owner, newAlert("c"))
		create(t, repo, stranger, newAlert("theirs"))
		got, err := repo.Alert(t.Context(), owner, first.ID)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(first, got); diff != "" {
			t.Errorf("alert differs (-want +got):\n%s", diff)
		}
		page, err := repo.Alerts(t.Context(), owner, id.ID{}, 2)
		if err != nil || len(page) != 2 || page[0].ID != third.ID || page[1].ID != second.ID {
			t.Fatalf("first page = %+v, %v, want c then b", page, err)
		}
		if page, _ = repo.Alerts(t.Context(), owner, page[1].ID, 2); len(page) != 1 || page[0].ID != first.ID {
			t.Errorf("second page = %+v, want a", page)
		}
		if _, err := repo.Alert(t.Context(), stranger, first.ID); !errors.Is(err, alert.ErrNotFound) {
			t.Errorf("another owner's alert = %v, want ErrNotFound", err)
		}
	})

	t.Run("updates the stored version only, resetting the state when asked", func(t *testing.T) {
		repo := newRepo(t)
		a := create(t, repo, owner, newAlert("a"))
		if err := repo.Commit(t.Context(), alert.Commit{States: map[id.ID]alert.State{a.ID: state}, At: T0}); err != nil {
			t.Fatal(err)
		}
		up := a
		up.Name, up.Version = "renamed", 2
		if err := repo.UpdateAlert(t.Context(), owner, up, 1, false); err != nil {
			t.Fatal(err)
		}
		o, err := repo.OwnedAlert(t.Context(), a.ID)
		if err != nil || o.Name != "renamed" || o.Owner != owner {
			t.Fatalf("OwnedAlert = %+v, %v", o, err)
		}
		if diff := cmp.Diff(state, o.State, nan); diff != "" {
			t.Errorf("state after an update without reset differs (-want +got):\n%s", diff)
		}
		if err := repo.UpdateAlert(t.Context(), owner, up, 1, false); !errors.Is(err, alert.ErrVersionMismatch) {
			t.Errorf("an update at a stale version = %v, want ErrVersionMismatch", err)
		}
		if err := repo.UpdateAlert(t.Context(), stranger, up, 2, false); !errors.Is(err, alert.ErrNotFound) {
			t.Errorf("another owner's update = %v, want ErrNotFound", err)
		}
		up.Version = 3
		if err := repo.UpdateAlert(t.Context(), owner, up, 2, true); err != nil {
			t.Fatal(err)
		}
		if o, _ = repo.OwnedAlert(t.Context(), a.ID); o.State.Started {
			t.Errorf("state after a reset = %+v, want the zero state", o.State)
		}
	})

	t.Run("commits states, events and disables together, or nothing", func(t *testing.T) {
		repo := newRepo(t)
		a, b := create(t, repo, owner, newAlert("a")), create(t, repo, owner, newAlert("b"))
		ev := alert.Event{ID: id.New(time.UnixMilli(T0 + 100)), Alert: a.ID, BarT: T0, FiredAt: T0 + 5, Values: state.PrevTick, Late: true}
		c := alert.Commit{States: map[id.ID]alert.State{a.ID: state, b.ID: state}, Events: []alert.Event{ev}, Disable: []id.ID{a.ID}, At: T0 + 5}
		if err := repo.Commit(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		events, err := repo.Events(t.Context(), owner, a.ID, id.ID{}, 10)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]alert.Event{ev}, events, nan); diff != "" {
			t.Errorf("events differ (-want +got):\n%s", diff)
		}
		enabled, err := repo.Enabled(t.Context())
		if err != nil || len(enabled) != 1 || enabled[0].ID != b.ID || !enabled[0].State.Started {
			t.Fatalf("enabled after disabling a = %+v, %v, want b with its state", enabled, err)
		}
		if got, _ := repo.Alert(t.Context(), owner, a.ID); got.Enabled || got.Version != 2 {
			t.Errorf("disabled alert = %+v, want disabled at version 2", got)
		}
		if _, err := repo.Events(t.Context(), stranger, a.ID, id.ID{}, 10); !errors.Is(err, alert.ErrNotFound) {
			t.Errorf("another owner's alert's events = %v, want ErrNotFound", err)
		}

		// The same event again fails, and with it the state written before it.
		fresh := state
		fresh.LastClosedT = T0 + 3_600_000
		if err := repo.Commit(t.Context(), alert.Commit{States: map[id.ID]alert.State{b.ID: fresh}, Events: []alert.Event{ev}, At: T0 + 6}); err == nil {
			t.Fatal("a commit repeating an event succeeded")
		}
		if o, _ := repo.OwnedAlert(t.Context(), b.ID); o.State.LastClosedT != T0 {
			t.Errorf("state after a failed commit = %d, want it unchanged at %d", o.State.LastClosedT, T0)
		}
	})

	t.Run("deletes an alert with its state and events", func(t *testing.T) {
		repo := newRepo(t)
		a := create(t, repo, owner, newAlert("a"))
		ev := alert.Event{ID: id.New(time.UnixMilli(T0 + 100)), Alert: a.ID, BarT: T0, FiredAt: T0, Values: state.PrevTick}
		if err := repo.Commit(t.Context(), alert.Commit{States: map[id.ID]alert.State{a.ID: state}, Events: []alert.Event{ev}, At: T0}); err != nil {
			t.Fatal(err)
		}
		if err := repo.DeleteAlert(t.Context(), stranger, a.ID); !errors.Is(err, alert.ErrNotFound) {
			t.Errorf("another owner's delete = %v, want ErrNotFound", err)
		}
		if err := repo.DeleteAlert(t.Context(), owner, a.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.OwnedAlert(t.Context(), a.ID); !errors.Is(err, alert.ErrNotFound) {
			t.Errorf("a deleted alert = %v, want ErrNotFound", err)
		}
		if err := repo.DeleteAlert(t.Context(), owner, a.ID); !errors.Is(err, alert.ErrNotFound) {
			t.Errorf("deleting it again = %v, want ErrNotFound", err)
		}
	})
}
