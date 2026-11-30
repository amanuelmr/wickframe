-- SPDX-License-Identifier: AGPL-3.0-only

-- name: Coverage :many
SELECT from_t, to_t
FROM candle_coverage
WHERE instrument_id = sqlc.arg(instrument_id) AND tf = sqlc.arg(tf)
    AND from_t < sqlc.arg(to_t) AND to_t > sqlc.arg(from_t)
ORDER BY from_t;

-- name: TouchingCoverage :many
SELECT from_t, to_t
FROM candle_coverage
WHERE instrument_id = sqlc.arg(instrument_id) AND tf = sqlc.arg(tf)
    AND from_t <= sqlc.arg(to_t) AND to_t >= sqlc.arg(from_t);

-- name: DeleteTouchingCoverage :exec
DELETE FROM candle_coverage
WHERE instrument_id = sqlc.arg(instrument_id) AND tf = sqlc.arg(tf)
    AND from_t <= sqlc.arg(to_t) AND to_t >= sqlc.arg(from_t);

-- name: InsertCoverage :exec
INSERT INTO candle_coverage (instrument_id, tf, from_t, to_t)
VALUES (sqlc.arg(instrument_id), sqlc.arg(tf), sqlc.arg(from_t), sqlc.arg(to_t));

-- name: LockCoverage :exec
SELECT pg_advisory_xact_lock(sqlc.arg(instrument_id)::integer, sqlc.arg(tf)::integer);
