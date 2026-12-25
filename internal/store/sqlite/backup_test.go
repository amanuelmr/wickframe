// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/amanuelmr/wickframe/internal/backup"
	"github.com/amanuelmr/wickframe/internal/marketdata"
	"github.com/amanuelmr/wickframe/internal/store/storetest"
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func count(t *testing.T, s *Store, table string) (n int) {
	t.Helper()
	if err := s.read.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestASnapshotRestoresWhileNothingElseHasTheDatabaseOpen(t *testing.T) {
	dir := t.TempDir()
	live := open(t, filepath.Join(dir, "live.db"))
	defer func() { _ = live.Close() }()
	if err := live.UpsertCandles(t.Context(), []marketdata.Candle{storetest.Bar(0), storetest.Bar(1)}); err != nil {
		t.Fatal(err)
	}
	// The server keeps the database open while it is copied.
	full, users := filepath.Join(dir, "full.db"), filepath.Join(dir, "users.db")
	if err := Snapshot(t.Context(), filepath.Join(dir, "live.db"), full, true); err != nil {
		t.Fatal(err)
	}
	if err := Snapshot(t.Context(), filepath.Join(dir, "live.db"), users, false); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(dir, "target.db")
	if err := Restore(t.Context(), target, full, false); err != nil {
		t.Fatalf("restore into a new file = %v", err)
	}
	other := open(t, target)
	if n := count(t, other, "candles"); n != 2 {
		t.Errorf("restored candles = %d, want 2", n)
	}
	if err := Restore(t.Context(), target, users, true); !errors.Is(err, backup.ErrInUse) {
		t.Errorf("restore while a server has it open = %v, want ErrInUse", err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	if err := Restore(t.Context(), target, users, false); !errors.Is(err, backup.ErrNotEmpty) {
		t.Errorf("restore over data without force = %v, want ErrNotEmpty", err)
	}
	if err := Restore(t.Context(), target, users, true); err != nil {
		t.Fatalf("restore with force = %v", err)
	}
	restored := open(t, target)
	defer func() { _ = restored.Close() }()
	if n := count(t, restored, "candles"); n != 0 {
		t.Errorf("candles after restoring a backup without market data = %d, want 0", n)
	}
	if count(t, restored, "users") != count(t, live, "users") {
		t.Error("the users differ from the live database's")
	}
}
