// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

type memRepo struct{ entries []Entry }

func (m *memRepo) Append(_ context.Context, e Entry) error {
	m.entries = append(m.entries, e)
	return nil
}

func (m *memRepo) Entries(context.Context, id.ID, int) ([]Entry, error) { return m.entries, nil }

func TestRecordStampsTheEntryAndCapsTheUserAgent(t *testing.T) {
	repo := &memRepo{}
	at := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	s := NewService(repo, clock.NewFake(at))
	if err := s.Record(t.Context(), Entry{Action: SignIn, Outcome: Failure, IP: "198.51.100.1", UserAgent: strings.Repeat("é", 300)}); err != nil {
		t.Fatal(err)
	}
	e := repo.entries[0]
	if e.ID == (id.ID{}) || e.At != at.UnixMilli() || e.Action != SignIn || e.Outcome != Failure || e.IP != "198.51.100.1" {
		t.Errorf("entry = %+v, want it stamped with an ID and the time", e)
	}
	if n := len([]rune(e.UserAgent)); n != maxUserAgent {
		t.Errorf("user agent of %d characters, want %d", n, maxUserAgent)
	}
}
