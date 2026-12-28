// SPDX-License-Identifier: AGPL-3.0-only

package alert_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/amanuelmr/wickframe/internal/alert"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// memRepo keeps alerts, states and events in memory; storetest checks the
// real stores against the same contract. failCommits makes that many commits
// fail, as a crash before the transaction ends would.
type memRepo struct {
	mu          sync.Mutex
	alerts      map[id.ID]alert.Owned
	events      []alert.Event
	outbox      []string // idempotency keys
	failCommits int
	// beforeCommit, if set, runs as a commit starts, before it is applied.
	beforeCommit func()
	// beforeUpdate, if set, runs as UpdateAlert starts.
	beforeUpdate func()
	// failWrites makes that many alert updates and deletes fail.
	failWrites int
}

func newMemRepo() *memRepo { return &memRepo{alerts: map[id.ID]alert.Owned{}} }

func (m *memRepo) Alerts(_ context.Context, owner, before id.ID, limit int) ([]alert.Alert, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []alert.Alert
	for _, o := range m.alerts {
		if o.Owner == owner && (before == id.ID{} || bytes.Compare(o.ID[:], before[:]) < 0) {
			out = append(out, o.Alert)
		}
	}
	slices.SortFunc(out, func(a, b alert.Alert) int { return bytes.Compare(b.ID[:], a.ID[:]) })
	return out[:min(limit, len(out))], nil
}

func (m *memRepo) Alert(_ context.Context, owner, a id.ID) (alert.Alert, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.alerts[a]
	if !ok || o.Owner != owner {
		return alert.Alert{}, alert.ErrNotFound
	}
	return o.Alert, nil
}

func (m *memRepo) CreateAlert(_ context.Context, owner id.ID, a alert.Alert) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.alerts[a.ID] = alert.Owned{Owner: owner, Alert: a}
	return nil
}

func (m *memRepo) UpdateAlert(_ context.Context, owner id.ID, a alert.Alert, expected int32, reset bool) error {
	if m.beforeUpdate != nil {
		m.beforeUpdate()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failed() {
		return errors.New("the update failed")
	}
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
		o.Generation++
	}
	m.alerts[a.ID] = o
	return nil
}

func (m *memRepo) DeleteAlert(_ context.Context, owner, a id.ID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failed() {
		return errors.New("the delete failed")
	}
	if o, ok := m.alerts[a]; !ok || o.Owner != owner {
		return alert.ErrNotFound
	}
	delete(m.alerts, a)
	return nil
}

func (m *memRepo) failed() bool {
	if m.failWrites == 0 {
		return false
	}
	m.failWrites--
	return true
}

func (m *memRepo) Events(context.Context, id.ID, id.ID, id.ID, int) ([]alert.Event, error) {
	return nil, nil
}

func (m *memRepo) Enabled(context.Context) ([]alert.Owned, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []alert.Owned
	for _, o := range m.alerts {
		if o.Enabled {
			out = append(out, o)
		}
	}
	return out, nil
}

func (m *memRepo) OwnedAlert(_ context.Context, a id.ID) (alert.Owned, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.alerts[a]
	if !ok {
		return alert.Owned{}, alert.ErrNotFound
	}
	return o, nil
}

func (m *memRepo) Commit(_ context.Context, c alert.Commit) error {
	if m.beforeCommit != nil {
		m.beforeCommit()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failCommits > 0 {
		m.failCommits--
		return errors.New("the transaction did not commit")
	}
	live := func(a id.ID) bool {
		o, ok := m.alerts[a]
		g, evaluated := c.Generations[a]
		return ok && o.Enabled && evaluated && o.Generation == g
	}
	for a, st := range c.States {
		if !live(a) {
			continue
		}
		o := m.alerts[a]
		o.State = st
		m.alerts[a] = o
	}
	for _, e := range c.Events {
		if !live(e.Alert) {
			continue
		}
		m.events = append(m.events, e)
		m.outbox = append(m.outbox, alert.AppKey(e.ID))
	}
	for _, a := range c.Disable {
		if o := m.alerts[a]; live(a) {
			o.Enabled = false
			o.Version++
			m.alerts[a] = o
		}
	}
	return nil
}

func (m *memRepo) Event(_ context.Context, e id.ID) (alert.Owned, alert.Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ev := range m.events {
		if ev.ID == e {
			return m.alerts[ev.Alert], ev, nil
		}
	}
	return alert.Owned{}, alert.Event{}, alert.ErrNotFound
}

// fired returns the events stored, oldest first.
func (m *memRepo) fired() []alert.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.events)
}
