// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/amanuelmr/wickframe/internal/store/sqlite/db"
)

// CountErrors calls failed for each statement the database fails, other than
// one whose context was cancelled.
func (s *Store) CountErrors(failed func()) { s.failed.Store(&failed) }

func (s *Store) count(err error) error {
	if err != nil && !errors.Is(err, context.Canceled) {
		if f := s.failed.Load(); f != nil {
			(*f)()
		}
	}
	return err
}

// queries returns the queries of a connection pool or transaction, counting
// their errors.
func (s *Store) queries(conn db.DBTX) *db.Queries { return db.New(counted{conn, s}) }

type counted struct {
	db.DBTX
	s *Store
}

func (c counted) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	r, err := c.DBTX.ExecContext(ctx, query, args...)
	return r, c.s.count(err)
}

func (c counted) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	st, err := c.DBTX.PrepareContext(ctx, query)
	return st, c.s.count(err)
}

func (c counted) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	rows, err := c.DBTX.QueryContext(ctx, query, args...)
	return rows, c.s.count(err)
}

// QueryRowContext counts the query's error, which Row.Err has without a Scan;
// no rows is not one.
func (c counted) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	row := c.DBTX.QueryRowContext(ctx, query, args...)
	_ = c.s.count(row.Err())
	return row
}
