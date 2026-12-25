-- SPDX-License-Identifier: AGPL-3.0-only

-- name: InsertSystemEvent :exec
INSERT INTO system_events (id, type, data, created_at)
VALUES (sqlc.arg(id), sqlc.arg(type), sqlc.arg(data), sqlc.arg(created_at));

-- name: InsertSystemOutbox :exec
INSERT INTO notification_outbox (id, system_event_id, channel_id, idempotency_key, status, attempts, next_attempt_at, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(system_event_id), sqlc.arg(channel_id), sqlc.arg(idempotency_key), 'pending', 0, sqlc.arg(at), sqlc.arg(at), sqlc.arg(at));

-- name: GetSystemEvent :one
SELECT id, type, data, created_at FROM system_events WHERE id = sqlc.arg(id);

-- name: ListEnabledChannels :many
SELECT * FROM notification_channels WHERE kind = sqlc.arg(kind) AND enabled = 1 ORDER BY id;
