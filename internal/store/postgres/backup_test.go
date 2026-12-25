// SPDX-License-Identifier: AGPL-3.0-only

//go:build integration

package postgres_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/amanuelmr/wickframe/internal/store/postgres"
)

func TestAFailedForcedRestoreLeavesTheDatabaseAsItWas(t *testing.T) {
	dsn := startPostgres(t)(t)
	s, err := postgres.Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	schema, files, err := s.Dump(t.Context(), dir, true)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	// Something only the database being replaced has, which no migration makes.
	if _, err := conn.Exec(t.Context(), "CREATE TABLE operator_notes (note text); INSERT INTO operator_notes VALUES ('keep me')"); err != nil {
		t.Fatal(err)
	}

	// A table that fails to load fails the restore after the old tables were
	// dropped and the schema migrated again.
	i := slices.IndexFunc(files, func(f string) bool { return strings.HasSuffix(f, "-users.copy") })
	if i < 0 {
		t.Fatalf("no users table among %v", files)
	}
	users := filepath.Join(dir, files[i])
	good, err := os.ReadFile(users) //nolint:gosec // G304: the test's own directory
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(users, []byte("not a binary COPY stream"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Load(t.Context(), dir, files, schema, true); err == nil {
		t.Fatal("restoring a damaged table succeeded")
	}
	var note string
	if err := conn.QueryRow(t.Context(), "SELECT note FROM operator_notes").Scan(&note); err != nil || note != "keep me" {
		t.Errorf("after a failed restore, the old database's row = %q, %v; want it kept", note, err)
	}

	if err := os.WriteFile(users, good, 0o600); err != nil { //nolint:gosec // G703: the test's own directory
		t.Fatal(err)
	}
	if err := s.Load(t.Context(), dir, files, schema, true); err != nil {
		t.Fatalf("restoring the good backup = %v", err)
	}
	var left bool
	if err := conn.QueryRow(t.Context(), "SELECT to_regclass('operator_notes') IS NOT NULL").Scan(&left); err != nil || left {
		t.Errorf("after a forced restore, the old table is left = %v, %v", left, err)
	}
}
