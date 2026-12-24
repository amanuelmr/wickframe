// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/audit"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// TestAudit runs the audit.Repository contract. newRepo must return an empty,
// migrated store each time it is called.
func TestAudit(t *testing.T, newRepo func(t *testing.T) audit.Repository) {
	repo := newRepo(t)
	actor := id.New(time.UnixMilli(T0))
	stored := make([]audit.Entry, 0, 3)
	for i := range 3 {
		e := audit.Entry{
			ID: id.New(time.UnixMilli(T0 + int64(i))), At: T0 + int64(i), Action: audit.SignIn, Target: "user:x",
			IP: "198.51.100.1", UserAgent: "test", Outcome: audit.Success, Detail: map[string]string{"n": string(rune('a' + i))},
		}
		if i > 0 {
			e.Actor = actor
		} else {
			e.Outcome, e.Detail = audit.Failure, map[string]string{}
		}
		if err := repo.Append(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		stored = append(stored, e)
	}
	newest, err := repo.Entries(t.Context(), id.ID{}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]audit.Entry{stored[2], stored[1]}, newest); diff != "" {
		t.Errorf("the newest two differ (-want +got):\n%s", diff)
	}
	older, err := repo.Entries(t.Context(), newest[1].ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]audit.Entry{stored[0]}, older); diff != "" {
		t.Errorf("the page before differs (-want +got):\n%s", diff)
	}
}
