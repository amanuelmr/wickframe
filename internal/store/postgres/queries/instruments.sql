-- SPDX-License-Identifier: AGPL-3.0-only

-- name: UpsertInstrument :exec
INSERT INTO instruments (source, symbol, display, kind, base, quote, tick_size, lot_size, session, timezone, status, updated_at)
VALUES (
    sqlc.arg(source), sqlc.arg(symbol), sqlc.arg(display), sqlc.arg(kind), sqlc.arg(base), sqlc.arg(quote),
    sqlc.arg(tick_size), sqlc.arg(lot_size), sqlc.arg(session), sqlc.arg(timezone), sqlc.arg(status), (extract(epoch FROM now()) * 1000)::bigint
)
ON CONFLICT (source, symbol) DO UPDATE SET
    display = excluded.display, kind = excluded.kind, base = excluded.base, quote = excluded.quote,
    tick_size = excluded.tick_size, lot_size = excluded.lot_size, session = excluded.session,
    timezone = excluded.timezone, status = excluded.status, updated_at = excluded.updated_at;

-- name: Instrument :one
SELECT *
FROM instruments
WHERE source = sqlc.arg(source) AND symbol = sqlc.arg(symbol);

-- name: SourceInstruments :many
SELECT *
FROM instruments
WHERE source = sqlc.arg(source)
ORDER BY symbol;

-- name: SearchInstruments :many
-- The rank expression is repeated because sqlc cannot read the columns of a
-- subquery; it must match marketdata.InstrumentQuery.Rank.
SELECT id, source, symbol, display, kind, base, quote, tick_size, lot_size, session, timezone, status,
    CASE WHEN upper(symbol) = upper(sqlc.arg(text)::text) THEN 0 WHEN status = 'active' THEN 1 WHEN status = 'halted' THEN 2 ELSE 3 END AS search_rank
FROM instruments
WHERE (symbol ILIKE sqlc.arg(prefix) OR display ILIKE sqlc.arg(prefix))
    AND (sqlc.arg(source)::text = '' OR source = sqlc.arg(source))
    AND (sqlc.arg(kind)::text = '' OR kind = sqlc.arg(kind))
    AND (CASE WHEN upper(symbol) = upper(sqlc.arg(text)::text) THEN 0 WHEN status = 'active' THEN 1 WHEN status = 'halted' THEN 2 ELSE 3 END > sqlc.arg(after_rank)::integer
        OR (CASE WHEN upper(symbol) = upper(sqlc.arg(text)::text) THEN 0 WHEN status = 'active' THEN 1 WHEN status = 'halted' THEN 2 ELSE 3 END = sqlc.arg(after_rank)::integer
            AND (source > sqlc.arg(after_source) OR (source = sqlc.arg(after_source) AND symbol > sqlc.arg(after_symbol)))))
ORDER BY search_rank, source, symbol
LIMIT sqlc.arg(row_limit);
