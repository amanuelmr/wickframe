// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/amanuelmr/wickframe/internal/identity"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/workspace"
)

// testdata/drawings-before-layouts.db is a database written before layouts
// existed: seven drawings on binance:BTCUSDT and an older one on
// binance:ETHUSDT, none in a layout.
func TestMigrationPutsDrawingsSavedBeforeLayoutsInOne(t *testing.T) {
	b, err := os.ReadFile("testdata/drawings-before-layouts.db")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wickframe.db")
	if err := os.WriteFile(path, b, 0o600); err != nil { //nolint:gosec // a path in the test's own temp dir
		t.Fatal(err)
	}
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for range 2 {
		if err := s.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	svc := workspace.NewService(s, clock.System{})
	ls, err := svc.Layouts(t.Context(), identity.PersonalOwner, "", 50, func(context.Context) string {
		t.Error("made a first layout although the migration made one")
		return "fake:DEMO"
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ls) != 1 || ls[0].Name != "Untitled" || !ls[0].Default || ls[0].Drawings != 8 {
		t.Fatalf("layouts = %+v, want one default Untitled with all 8 drawings", ls)
	}
	var doc struct {
		Panes []struct{ Instrument string } `json:"panes"`
	}
	if err := json.Unmarshal(ls[0].Doc, &doc); err != nil || len(doc.Panes) != 1 || doc.Panes[0].Instrument != "binance:BTCUSDT" {
		t.Errorf("doc = %s (%v), want it open on binance:BTCUSDT, where the drawing changed last is", ls[0].Doc, err)
	}
	for instrument, want := range map[string]int{"binance:BTCUSDT": 7, "binance:ETHUSDT": 1} {
		ds, err := s.Drawings(t.Context(), identity.PersonalOwner, ls[0].ID, instrument)
		if err != nil || len(ds) != want {
			t.Errorf("%s: %d drawings (%v), want %d", instrument, len(ds), err, want)
		}
	}
}
