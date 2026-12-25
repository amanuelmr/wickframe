// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/amanuelmr/wickframe/internal/backup"
	"github.com/amanuelmr/wickframe/migrations"
)

// serverLock is the advisory lock every server holds shared while it runs, so
// a restore, which takes it exclusively, cannot run under one.
const serverLock = int64(0x7769636b66726d65) // "wickfrme"

// HoldServerLock takes the server lock shared until release is called. It
// fails while a restore runs.
func (s *Store) HoldServerLock(ctx context.Context) (release func(), err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("postgres server lock: %w", err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock_shared($1)", serverLock).Scan(&ok); err != nil {
		conn.Release()
		return nil, fmt.Errorf("postgres server lock: %w", err)
	}
	if !ok {
		conn.Release()
		return nil, errors.New("a restore is running on the database: start the server once it ends")
	}
	return func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock_shared($1)", serverLock)
		conn.Release()
	}, nil
}

// tables lists the tables of the current schema in the order they were made,
// which is an order their foreign keys allow loading them in.
const tables = `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = current_schema() AND c.relkind = 'r' AND c.relname <> 'goose_db_version' ORDER BY c.oid`

// Dump writes every table to its own file in dir, in binary COPY format, from
// one snapshot, so a server may keep running; it leaves out the market data
// unless marketData. It returns the schema version and the files in the order
// to load them.
func (s *Store) Dump(ctx context.Context, dir string, marketData bool) (schema int64, files []string, err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("postgres dump: %w", err)
	}
	defer conn.Release()
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return 0, nil, fmt.Errorf("postgres dump: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := tx.QueryRow(ctx, "SELECT max(version_id) FROM goose_db_version WHERE is_applied").Scan(&schema); err != nil {
		return 0, nil, fmt.Errorf("postgres schema version: %w", err)
	}
	names, err := names(ctx, tx)
	if err != nil {
		return 0, nil, err
	}
	for i, t := range names {
		if !marketData && slices.Contains(backup.MarketTables, t) {
			continue
		}
		name := fmt.Sprintf("%03d-%s.copy", i, t)
		if err := copyTo(ctx, conn, t, filepath.Join(dir, name)); err != nil {
			return 0, nil, err
		}
		files = append(files, name)
	}
	return schema, files, nil
}

func names(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
},
) ([]string, error) {
	rows, err := q.Query(ctx, tables)
	if err != nil {
		return nil, fmt.Errorf("postgres tables: %w", err)
	}
	ts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("postgres tables: %w", err)
	}
	return ts, nil
}

func copyTo(ctx context.Context, conn *pgxpool.Conn, table, path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: a file in the backup's own directory
	if err != nil {
		return fmt.Errorf("dump %s: %w", table, err)
	}
	_, err = conn.Conn().PgConn().CopyTo(ctx, f, "COPY "+pgx.Identifier{table}.Sanitize()+" TO STDOUT (FORMAT binary)")
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("dump %s: %w", table, err)
	}
	return nil
}

// Load restores the files Dump wrote, in dir, into this database, which must
// have no tables unless force, and leaves it at schema; run Migrate after. It
// refuses while a server holds the database.
func (s *Store) Load(ctx context.Context, dir string, files []string, schema int64, force bool) error {
	dc, err := stdlib.GetPoolConnector(s.pool).Connect(ctx)
	if err != nil {
		return fmt.Errorf("postgres restore: %w", err)
	}
	defer func() { _ = dc.Close() }()
	conn := dc.(*stdlib.Conn).Conn()
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", serverLock).Scan(&ok); err != nil {
		return fmt.Errorf("postgres restore: %w", err)
	}
	if !ok {
		return backup.ErrInUse
	}
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", serverLock) }()

	// One transaction drops the old tables, migrates and loads, so a failure
	// leaves the database as it was.
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("postgres restore: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var existing []string
	if err := tx.QueryRow(ctx, `SELECT coalesce(array_agg(tablename::text), '{}') FROM pg_tables WHERE schemaname = current_schema()`).Scan(&existing); err != nil {
		return fmt.Errorf("postgres restore: %w", err)
	}
	if len(existing) > 0 {
		if !force {
			return backup.ErrNotEmpty
		}
		ids := make([]string, len(existing))
		for i, t := range existing {
			ids[i] = pgx.Identifier{t}.Sanitize()
		}
		if _, err := tx.Exec(ctx, "DROP TABLE "+strings.Join(ids, ", ")+" CASCADE"); err != nil {
			return fmt.Errorf("postgres restore: drop the old tables: %w", err)
		}
		// Migrations make functions too, such as the audit log's trigger function.
		var funcs []string
		if err := tx.QueryRow(ctx, `SELECT coalesce(array_agg(oid::regprocedure::text), '{}') FROM pg_proc WHERE pronamespace = current_schema()::regnamespace`).Scan(&funcs); err != nil {
			return fmt.Errorf("postgres restore: %w", err)
		}
		if len(funcs) > 0 {
			if _, err := tx.Exec(ctx, "DROP FUNCTION "+strings.Join(funcs, ", ")+" CASCADE"); err != nil {
				return fmt.Errorf("postgres restore: drop the old functions: %w", err)
			}
		}
	}
	sqlDB := sql.OpenDB(inTx{dc.(*stdlib.Conn)})
	sqlDB.SetMaxOpenConns(1)
	defer func() { _ = sqlDB.Close() }()
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.Postgres, goose.WithGoMigrations(migrations.PostgresGo...))
	if err != nil {
		return fmt.Errorf("postgres migrations: %w", err)
	}
	if _, err := p.UpTo(ctx, schema); err != nil {
		return fmt.Errorf("postgres restore: migrate to %d: %w", schema, err)
	}
	all, err := names(ctx, tx)
	if err != nil {
		return err
	}
	// The migrations may have added rows, such as the setup placeholder. Only
	// tables with rows are truncated, as audit_log refuses even an empty TRUNCATE.
	var ids []string
	for _, t := range all {
		id := pgx.Identifier{t}.Sanitize()
		var rows bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM "+id+")").Scan(&rows); err != nil {
			return fmt.Errorf("postgres restore: %w", err)
		}
		if rows {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		if _, err := tx.Exec(ctx, "TRUNCATE "+strings.Join(ids, ", ")+" CASCADE"); err != nil {
			return fmt.Errorf("postgres restore: %w", err)
		}
	}
	for _, name := range files {
		_, table, ok := strings.Cut(strings.TrimSuffix(name, ".copy"), "-")
		if !ok || !slices.Contains(all, table) {
			return fmt.Errorf("the archive has %s, for a table schema %d does not have", name, schema)
		}
		if err := copyFrom(ctx, tx, table, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	// COPY writes identity columns as given, so their sequences start after them.
	if _, err := tx.Exec(ctx, `DO $$ DECLARE c record; BEGIN
FOR c IN SELECT table_name, column_name FROM information_schema.columns WHERE table_schema = current_schema() AND is_identity = 'YES' LOOP
  EXECUTE format('SELECT setval(pg_get_serial_sequence(%L, %L), coalesce(max(%I), 0) + 1, false) FROM %I', c.table_name, c.column_name, c.column_name, c.table_name);
END LOOP; END $$`); err != nil {
		return fmt.Errorf("postgres restore: reset sequences: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("postgres restore: %w", err)
	}
	return nil
}

// inTx is a database/sql connector for one connection inside a transaction,
// on which goose's transactions are savepoints, so its migrations commit only
// with that transaction.
type inTx struct{ *stdlib.Conn }

func (c inTx) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c inTx) Driver() driver.Driver                        { return stdlib.GetDefaultDriver() }

// Close leaves the connection to Load, which releases it.
func (c inTx) Close() error { return nil }

func (c inTx) BeginTx(ctx context.Context, _ driver.TxOptions) (driver.Tx, error) {
	if _, err := c.Conn.Conn().Exec(ctx, "SAVEPOINT goose"); err != nil {
		return nil, fmt.Errorf("savepoint: %w", err)
	}
	return savepoint{c.Conn.Conn()}, nil
}

type savepoint struct{ conn *pgx.Conn }

func (s savepoint) Commit() error {
	_, err := s.conn.Exec(context.Background(), "RELEASE SAVEPOINT goose")
	return err //nolint:wrapcheck // database/sql's own error path
}

func (s savepoint) Rollback() error {
	_, err := s.conn.Exec(context.Background(), "ROLLBACK TO SAVEPOINT goose")
	return err //nolint:wrapcheck // database/sql's own error path
}

func copyFrom(ctx context.Context, tx pgx.Tx, table, path string) error {
	f, err := os.Open(path) //nolint:gosec // G304: a file the restore extracted
	if err != nil {
		return fmt.Errorf("restore %s: %w", table, err)
	}
	defer func() { _ = f.Close() }()
	if _, err := tx.Conn().PgConn().CopyFrom(ctx, f, "COPY "+pgx.Identifier{table}.Sanitize()+" FROM STDIN (FORMAT binary)"); err != nil {
		return fmt.Errorf("restore %s: %w", table, err)
	}
	return nil
}
