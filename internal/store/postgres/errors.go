// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
)

// CountErrors calls failed for each query the database fails, other than one
// whose context was cancelled, and for each connection it cannot open, as when
// the server is down.
func (s *Store) CountErrors(failed func()) { s.tracer.failed.Store(&failed) }

// errorTracer sees every query, in a transaction or not, as it ends, and
// every connection the pool opens.
type errorTracer struct{ failed atomic.Pointer[func()] }

func (t *errorTracer) TraceConnectStart(ctx context.Context, _ pgx.TraceConnectStartData) context.Context {
	return ctx
}

func (t *errorTracer) TraceConnectEnd(_ context.Context, data pgx.TraceConnectEndData) {
	t.count(data.Err)
}

func (t *errorTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (t *errorTracer) TraceQueryEnd(_ context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	t.count(data.Err)
}

func (t *errorTracer) count(err error) {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if f := t.failed.Load(); f != nil {
		(*f)()
	}
}
