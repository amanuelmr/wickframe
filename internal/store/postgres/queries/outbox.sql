-- SPDX-License-Identifier: AGPL-3.0-only

-- name: DueOutbox :many
SELECT id, event_id, idempotency_key, attempts FROM notification_outbox
WHERE status = 'pending' AND next_attempt_at <= sqlc.arg(now)
ORDER BY next_attempt_at, id
LIMIT sqlc.arg(page_size);

-- name: MarkOutboxDelivered :exec
UPDATE notification_outbox SET status = 'delivered', attempts = attempts + 1, last_error = NULL, updated_at = sqlc.arg(at)
WHERE id = sqlc.arg(id);
