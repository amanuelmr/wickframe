// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/amanuelmr/wickframe/internal/backup"
)

// Snapshot writes a consistent copy of the database at path to dst, which
// must not exist, while a server may be using it, without the market data
// unless marketData.
func Snapshot(ctx context.Context, path, dst string, marketData bool) error {
	src, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&mode=ro")
	if err != nil {
		return fmt.Errorf("open sqlite %s: %w", path, err)
	}
	defer func() { _ = src.Close() }()
	if _, err := src.ExecContext(ctx, "VACUUM INTO ?", dst); err != nil {
		return fmt.Errorf("snapshot %s: %w", path, err)
	}
	if marketData {
		return nil
	}
	snap, err := sql.Open("sqlite", dst)
	if err != nil {
		return fmt.Errorf("open the snapshot: %w", err)
	}
	defer func() { _ = snap.Close() }()
	for _, t := range backup.MarketTables {
		if _, err := snap.ExecContext(ctx, "DELETE FROM "+t); err != nil { //nolint:gosec // G202: a constant table name
			return fmt.Errorf("leave out %s: %w", t, err)
		}
	}
	if _, err := snap.ExecContext(ctx, "VACUUM"); err != nil {
		return fmt.Errorf("compact the snapshot: %w", err)
	}
	return nil
}

// Restore replaces the database at path with the snapshot at src. It refuses
// while any other connection has the database open, as a server does, and
// unless force when the database has any table.
func Restore(ctx context.Context, path, src string, force bool) error {
	// In exclusive locking mode the lock outlives the transaction, and taking
	// it fails while another connection, even an idle one, has the file open.
	d, err := sql.Open("sqlite", path+"?_pragma=locking_mode(EXCLUSIVE)&_pragma=busy_timeout(0)")
	if err != nil {
		return fmt.Errorf("open sqlite %s: %w", path, err)
	}
	defer func() { _ = d.Close() }()
	conn, err := d.Conn(ctx)
	if err != nil {
		return fmt.Errorf("open sqlite %s: %w", path, err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		if se := (*sqlite.Error)(nil); errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_BUSY {
			return backup.ErrInUse
		}
		return fmt.Errorf("lock %s: %w", path, err)
	}
	var tables int
	err = conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type = 'table'").Scan(&tables)
	if _, cerr := conn.ExecContext(ctx, "COMMIT"); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if tables > 0 && !force {
		return backup.ErrNotEmpty
	}
	err = conn.Raw(func(dc any) error {
		r, err := dc.(interface {
			NewRestore(string) (*sqlite.Backup, error)
		}).NewRestore(src)
		if err != nil {
			return err //nolint:wrapcheck // wrapped below
		}
		if _, err := r.Step(-1); err != nil {
			return errors.Join(err, r.Finish())
		}
		return r.Finish() //nolint:wrapcheck // wrapped below
	})
	if err != nil {
		return fmt.Errorf("restore %s: %w", path, err)
	}
	return nil
}
