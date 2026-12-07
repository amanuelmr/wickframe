-- SPDX-License-Identifier: AGPL-3.0-only

-- name: InsertGap :exec
INSERT INTO candle_gaps (id, instrument_id, tf, from_t, to_t, reason, status, updated_at)
VALUES (
    sqlc.arg(id), sqlc.arg(instrument_id), sqlc.arg(tf), sqlc.arg(from_t), sqlc.arg(to_t),
    sqlc.arg(reason), sqlc.arg(status), sqlc.arg(updated_at)
);

-- name: SeriesGaps :many
SELECT id, instrument_id, tf, from_t, to_t, reason, status, updated_at
FROM candle_gaps
WHERE instrument_id = sqlc.arg(instrument_id) AND tf = sqlc.arg(tf) AND status = sqlc.arg(status)
ORDER BY from_t, id;

-- name: SeriesGapsIn :many
SELECT id, instrument_id, tf, from_t, to_t, reason, status, updated_at
FROM candle_gaps
WHERE instrument_id = sqlc.arg(instrument_id) AND tf = sqlc.arg(tf) AND status = sqlc.arg(status)
    AND from_t < sqlc.arg(to_t) AND to_t > sqlc.arg(from_t)
ORDER BY from_t, id;

-- name: GapsWithStatus :many
SELECT id, instrument_id, tf, from_t, to_t, reason, status, updated_at
FROM candle_gaps
WHERE status = sqlc.arg(status)
ORDER BY from_t, id;

-- name: SetGapStatus :execrows
UPDATE candle_gaps
SET status = sqlc.arg(status), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id);
