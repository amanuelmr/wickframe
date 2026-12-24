// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/notify"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// OutboxStore is a store's alerts and the outbox their firings fill.
type OutboxStore interface {
	alert.Repository
	notify.Outbox
}

// TestOutbox runs the notify.Outbox contract on the rows alert commits
// write. newStore must return an empty, migrated store each time it is
// called.
func TestOutbox(t *testing.T, newStore func(t *testing.T) OutboxStore) {
	s := newStore(t)
	owner := id.New(time.UnixMilli(T0))
	a := alert.Alert{
		ID: id.New(time.UnixMilli(T0)), Name: "a", Instrument: "fake:DEMO", TF: marketdata.TF1m, Policy: alert.OncePerBar,
		Enabled: true, Version: 1, Condition: alert.Condition{Op: alert.GreaterThan, A: alert.Operand{Kind: alert.Price}, B: &alert.Operand{Kind: alert.Value, Value: 1}},
	}
	if err := s.CreateAlert(t.Context(), owner, a); err != nil {
		t.Fatal(err)
	}
	events := make([]alert.Event, 0, 3)
	for i := range 3 {
		events = append(events, alert.Event{ID: id.New(time.UnixMilli(T0 + int64(i))), Alert: a.ID, BarT: T0, FiredAt: T0 + int64(i), Values: alert.Values{A: 2, B: 1, Upper: alert.NA, Ref: alert.NA}})
		if err := s.Commit(t.Context(), alert.Commit{Events: events[i : i+1], At: T0 + int64(i), Generations: map[id.ID]int32{a.ID: 0}}); err != nil {
			t.Fatal(err)
		}
	}
	if due, err := s.Due(t.Context(), T0, 10); err != nil || len(due) != 1 || due[0].Event != events[0].ID || due[0].Key != alert.AppKey(events[0].ID) {
		t.Fatalf("due at the first firing = %+v, %v, want its delivery", due, err)
	}
	due, err := s.Due(t.Context(), T0+10, 2)
	if err != nil || len(due) != 2 || due[0].Event != events[0].ID || due[1].Event != events[1].ID {
		t.Fatalf("due, two at most = %+v, %v, want the first two, oldest first", due, err)
	}
	if err := s.Delivered(t.Context(), due[0].ID, T0+20); err != nil {
		t.Fatal(err)
	}
	if due, _ = s.Due(t.Context(), T0+30, 10); len(due) != 2 || due[0].Event != events[1].ID {
		t.Errorf("due after delivering the first = %+v, want the other two", due)
	}
}
