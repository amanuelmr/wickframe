-- SPDX-License-Identifier: AGPL-3.0-only

-- name: FinishOutbox :exec
UPDATE notification_outbox
SET status = sqlc.arg(status), next_attempt_at = sqlc.arg(next_attempt_at), last_error = sqlc.narg(last_error), updated_at = sqlc.arg(at)
WHERE id = sqlc.arg(id);

-- name: InsertAttempt :exec
INSERT INTO notification_attempts (id, outbox_id, at, duration_ms, result, http_status, error)
VALUES (sqlc.arg(id), sqlc.arg(outbox_id), sqlc.arg(at), sqlc.arg(duration_ms), sqlc.arg(result), sqlc.narg(http_status), sqlc.narg(error));

-- name: SetChannelProblem :exec
UPDATE notification_channels SET problem = sqlc.arg(problem) WHERE id = sqlc.arg(id);

-- name: ListDeliveries :many
SELECT o.id, COALESCE(o.event_id, o.system_event_id) AS event_id, COALESCE(se.type, 'alert.fired') AS event_type, e.alert_id,
    COALESCE(a.name, '') AS alert_name, o.channel_id, COALESCE(c.name, '') AS channel_name, COALESCE(c.kind, '') AS kind,
    o.status, o.attempts, o.next_attempt_at, COALESCE(o.last_error, '') AS last_error, o.created_at, o.updated_at
FROM notification_outbox o
LEFT JOIN alert_events e ON e.id = o.event_id
LEFT JOIN alerts a ON a.id = e.alert_id
LEFT JOIN system_events se ON se.id = o.system_event_id
LEFT JOIN notification_channels c ON c.id = o.channel_id
WHERE COALESCE(a.owner_id, c.owner_id) = sqlc.arg(owner_id) AND o.channel_id IS NOT NULL AND o.id < sqlc.arg(before)
    AND (sqlc.arg(status)::text = '' OR o.status = sqlc.arg(status))
    AND (sqlc.narg(alert)::uuid IS NULL OR e.alert_id = sqlc.narg(alert))
ORDER BY o.id DESC
LIMIT sqlc.arg(page_size);

-- name: GetDelivery :one
SELECT o.id, COALESCE(o.event_id, o.system_event_id) AS event_id, COALESCE(se.type, 'alert.fired') AS event_type, e.alert_id,
    COALESCE(a.name, '') AS alert_name, o.channel_id, COALESCE(c.name, '') AS channel_name, COALESCE(c.kind, '') AS kind,
    o.status, o.attempts, o.next_attempt_at, COALESCE(o.last_error, '') AS last_error, o.created_at, o.updated_at
FROM notification_outbox o
LEFT JOIN alert_events e ON e.id = o.event_id
LEFT JOIN alerts a ON a.id = e.alert_id
LEFT JOIN system_events se ON se.id = o.system_event_id
LEFT JOIN notification_channels c ON c.id = o.channel_id
WHERE o.id = sqlc.arg(id) AND COALESCE(a.owner_id, c.owner_id) = sqlc.arg(owner_id) AND o.channel_id IS NOT NULL;

-- name: ListAttempts :many
SELECT id, outbox_id, at, duration_ms, result, http_status, error FROM notification_attempts
WHERE outbox_id = sqlc.arg(outbox_id) ORDER BY id;

-- name: RetryDelivery :execrows
UPDATE notification_outbox SET status = 'pending', next_attempt_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE notification_outbox.id = sqlc.arg(id) AND status = 'failed' AND channel_id IS NOT NULL
    AND (event_id IN (SELECT e.id FROM alert_events e JOIN alerts a ON a.id = e.alert_id WHERE a.owner_id = sqlc.arg(owner_id))
        OR system_event_id IS NOT NULL AND channel_id IN (SELECT c.id FROM notification_channels c WHERE c.owner_id = sqlc.arg(owner_id)));

-- name: ClaimOutbox :many
WITH due AS (
    SELECT id FROM notification_outbox WHERE status = 'pending' AND next_attempt_at <= sqlc.arg(now)
    ORDER BY next_attempt_at, id LIMIT sqlc.arg(page_size)
    FOR UPDATE SKIP LOCKED
)
UPDATE notification_outbox o SET attempts = o.attempts + 1, next_attempt_at = sqlc.arg(until), updated_at = sqlc.arg(now)
FROM due WHERE o.id = due.id
RETURNING o.id, o.event_id, o.system_event_id, o.channel_id, o.idempotency_key, o.attempts, o.next_attempt_at;

-- name: CountOutbox :many
SELECT status, count(*) AS n FROM notification_outbox WHERE status IN ('pending', 'failed') GROUP BY status;
