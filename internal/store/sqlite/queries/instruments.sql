-- SPDX-License-Identifier: AGPL-3.0-only

-- name: UpsertInstrument :exec
INSERT INTO instruments (source, symbol, display, kind, base, quote, tick_size, lot_size, session, timezone, status, updated_at)
VALUES (
    sqlc.arg(source), sqlc.arg(symbol), sqlc.arg(display), sqlc.arg(kind), sqlc.arg(base), sqlc.arg(quote),
    sqlc.arg(tick_size), sqlc.arg(lot_size), sqlc.arg(session), sqlc.arg(timezone), sqlc.arg(status), CAST(unixepoch('subsec') * 1000 AS INTEGER)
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
SELECT *
FROM instruments
WHERE (symbol LIKE sqlc.arg(prefix) OR display LIKE sqlc.arg(prefix))
    AND (CAST(sqlc.arg(source) AS TEXT) = '' OR source = sqlc.arg(source))
    AND (CAST(sqlc.arg(kind) AS TEXT) = '' OR kind = sqlc.arg(kind))
    AND (source > sqlc.arg(after_source) OR (source = sqlc.arg(after_source) AND symbol > sqlc.arg(after_symbol)))
ORDER BY source, symbol
LIMIT sqlc.arg(row_limit);
