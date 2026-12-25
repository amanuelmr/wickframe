// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/amanuelmr/wickframe/internal/backup"
	"github.com/amanuelmr/wickframe/internal/config"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/store/postgres"
	"github.com/amanuelmr/wickframe/internal/store/sqlite"
	"github.com/amanuelmr/wickframe/migrations"
)

// snapshotName is a SQLite backup's one file.
const snapshotName = "wickframe.db"

func sqlitePath(c config.Config) string {
	return cmp.Or(c.Database.SQLite.Path, filepath.Join(c.DataDir, "wickframe.db"))
}

// Backup writes a backup of the configured database to output while a server
// may be using it, without the market data unless marketData.
func Backup(ctx context.Context, c config.Config, version, output string, marketData bool) (backup.Manifest, error) {
	tmp, err := os.MkdirTemp(filepath.Dir(output), ".wickframe-backup-*")
	if err != nil {
		return backup.Manifest{}, fmt.Errorf("make a working directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	m := backup.Manifest{Version: version, Driver: c.Database.Driver, CreatedAt: clock.System{}.Now().UTC().Truncate(time.Second), MarketData: marketData}
	var files []string
	if c.Database.Driver == "postgres" {
		s, err := postgres.Open(ctx, c.Database.Postgres.DSN)
		if err != nil {
			return backup.Manifest{}, err
		}
		defer s.Close()
		if m.Schema, files, err = s.Dump(ctx, tmp, marketData); err != nil {
			return backup.Manifest{}, err
		}
	} else {
		snap := filepath.Join(tmp, snapshotName)
		if err := sqlite.Snapshot(ctx, sqlitePath(c), snap, marketData); err != nil {
			return backup.Manifest{}, err
		}
		if m.Schema, err = sqliteSchema(ctx, snap); err != nil {
			return backup.Manifest{}, err
		}
		files = []string{snapshotName}
	}
	if err := backup.Write(output, m, tmp, files); err != nil {
		return backup.Manifest{}, err
	}
	return m, nil
}

func sqliteSchema(ctx context.Context, path string) (int64, error) {
	s, err := sqlite.Open(ctx, path)
	if err != nil {
		return 0, err
	}
	current, _, err := s.SchemaVersions(ctx)
	return current, errors.Join(err, s.Close())
}

// Restore replaces the configured database with the backup at archive, which
// it checks first, then migrates it to this binary's schema. It refuses while a
// server holds the database, and unless force when the database has data.
func Restore(ctx context.Context, c config.Config, archive string, force bool) (backup.Manifest, error) {
	dir := os.TempDir()
	if c.Database.Driver != "postgres" {
		dir = filepath.Dir(sqlitePath(c))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return backup.Manifest{}, fmt.Errorf("create the data directory: %w", err)
		}
	}
	tmp, err := os.MkdirTemp(dir, ".wickframe-restore-*")
	if err != nil {
		return backup.Manifest{}, fmt.Errorf("make a working directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	m, err := backup.Extract(archive, tmp)
	if err != nil {
		return backup.Manifest{}, err
	}
	newest := migrations.Newest(migrations.SQLite, migrations.SQLiteGo)
	if c.Database.Driver == "postgres" {
		newest = migrations.Newest(migrations.Postgres, migrations.PostgresGo)
	}
	switch {
	case m.Driver != c.Database.Driver:
		return m, fmt.Errorf("the backup is of a %s database and database.driver is %s", m.Driver, c.Database.Driver)
	case m.Schema > newest:
		return m, fmt.Errorf("the backup's schema is at migration %d, newer than this binary's %d: restore it with Wickframe %s or later", m.Schema, newest, m.Version)
	}
	clk := clock.System{}
	if c.Database.Driver == "postgres" {
		s, err := postgres.Open(ctx, c.Database.Postgres.DSN)
		if err != nil {
			return m, err
		}
		defer s.Close()
		names := make([]string, len(m.Files))
		for i, f := range m.Files {
			names[i] = f.Name
		}
		if err := s.Load(ctx, tmp, names, m.Schema, force); err != nil {
			return m, err
		}
	} else if err := sqlite.Restore(ctx, sqlitePath(c), filepath.Join(tmp, snapshotName), force); err != nil {
		return m, err
	}
	s, _, closeStore, err := openDatabase(ctx, c, clk)
	if err != nil {
		return m, err
	}
	return m, errors.Join(migrate(ctx, s, true), closeStore())
}
