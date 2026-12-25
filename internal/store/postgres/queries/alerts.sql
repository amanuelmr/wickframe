-- SPDX-License-Identifier: AGPL-3.0-only

-- name: ListAlerts :many
SELECT id, name, instrument_key, tf, condition, policy, rearm_ms, expires_at, enabled, version, created_at, updated_at, message
FROM alerts WHERE owner_id = sqlc.arg(owner_id) AND id < sqlc.arg(before)
ORDER BY id DESC
LIMIT sqlc.arg(page_size);

-- name: GetAlert :one
SELECT id, name, instrument_key, tf, condition, policy, rearm_ms, expires_at, enabled, version, created_at, updated_at, message
FROM alerts WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);

-- name: InsertAlert :exec
INSERT INTO alerts (id, owner_id, name, instrument_key, tf, condition, policy, rearm_ms, expires_at, enabled, version, created_at, updated_at, message)
VALUES (sqlc.arg(id), sqlc.arg(owner_id), sqlc.arg(name), sqlc.arg(instrument_key), sqlc.arg(tf), sqlc.arg(condition), sqlc.arg(policy),
    sqlc.arg(rearm_ms), sqlc.arg(expires_at), sqlc.arg(enabled), sqlc.arg(version), sqlc.arg(created_at), sqlc.arg(updated_at), sqlc.arg(message));

-- name: UpdateAlert :execrows
UPDATE alerts
SET name = sqlc.arg(name), instrument_key = sqlc.arg(instrument_key), tf = sqlc.arg(tf), condition = sqlc.arg(condition),
    policy = sqlc.arg(policy), rearm_ms = sqlc.arg(rearm_ms), expires_at = sqlc.arg(expires_at), enabled = sqlc.arg(enabled),
    version = sqlc.arg(version), updated_at = sqlc.arg(updated_at), message = sqlc.arg(message), generation = generation + sqlc.arg(reset)
WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id) AND version = sqlc.arg(expected);

-- name: AlertExists :one
SELECT count(*) FROM alerts WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);

-- name: DeleteAlert :execrows
DELETE FROM alerts WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);

-- name: ListAlertEvents :many
SELECT id, alert_id, bar_t, fired_at, vals, late
FROM alert_events WHERE alert_id = sqlc.arg(alert_id) AND id < sqlc.arg(before)
ORDER BY id DESC
LIMIT sqlc.arg(page_size);

-- name: ListEnabledAlerts :many
SELECT a.id, a.owner_id, a.name, a.instrument_key, a.tf, a.condition, a.policy, a.rearm_ms, a.expires_at, a.enabled, a.version,
    a.created_at, a.updated_at, s.state, a.generation, a.message
FROM alerts a LEFT JOIN alert_state s ON s.alert_id = a.id
WHERE a.enabled = true;

-- name: GetOwnedAlert :one
SELECT a.id, a.owner_id, a.name, a.instrument_key, a.tf, a.condition, a.policy, a.rearm_ms, a.expires_at, a.enabled, a.version,
    a.created_at, a.updated_at, s.state, a.generation, a.message
FROM alerts a LEFT JOIN alert_state s ON s.alert_id = a.id
WHERE a.id = sqlc.arg(id);

-- name: UpsertAlertState :exec
INSERT INTO alert_state (alert_id, state, updated_at) VALUES (sqlc.arg(alert_id), sqlc.arg(state), sqlc.arg(updated_at))
ON CONFLICT (alert_id) DO UPDATE SET state = excluded.state, updated_at = excluded.updated_at;

-- name: DeleteAlertState :exec
DELETE FROM alert_state WHERE alert_id = sqlc.arg(alert_id);

-- name: InsertAlertEvent :exec
INSERT INTO alert_events (id, alert_id, bar_t, fired_at, vals, late)
VALUES (sqlc.arg(id), sqlc.arg(alert_id), sqlc.arg(bar_t), sqlc.arg(fired_at), sqlc.arg(vals), sqlc.arg(late));

-- name: InsertOutbox :exec
INSERT INTO notification_outbox (id, event_id, channel_id, idempotency_key, status, attempts, next_attempt_at, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(event_id), NULL, sqlc.arg(idempotency_key), 'pending', 0, sqlc.arg(at), sqlc.arg(at), sqlc.arg(at));

-- name: DisableAlert :exec
UPDATE alerts SET enabled = false, version = version + 1, updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND enabled = true;

-- name: LiveAlertGeneration :one
-- FOR SHARE makes a pause or change of the alert wait for the commit reading
-- it, or the commit wait for theirs and read the new row.
SELECT generation FROM alerts WHERE id = sqlc.arg(id) AND enabled = true FOR SHARE;

-- name: DeleteAlertChannels :exec
DELETE FROM alert_channels WHERE alert_id = sqlc.arg(alert_id);

-- name: InsertAlertChannel :execrows
INSERT INTO alert_channels (alert_id, channel_id)
SELECT sqlc.arg(alert_id), id FROM notification_channels WHERE id = sqlc.arg(channel_id) AND owner_id = sqlc.arg(owner_id);

-- name: ListAlertChannels :many
SELECT channel_id FROM alert_channels WHERE alert_id = sqlc.arg(alert_id) ORDER BY channel_id;

-- name: ListOwnerAlertChannels :many
SELECT ac.alert_id, ac.channel_id FROM alert_channels ac JOIN alerts a ON a.id = ac.alert_id
WHERE a.owner_id = sqlc.arg(owner_id) ORDER BY ac.alert_id, ac.channel_id;

-- name: ListEnabledAlertChannels :many
SELECT ac.alert_id, ac.channel_id FROM alert_channels ac JOIN alerts a ON a.id = ac.alert_id
WHERE a.enabled = true ORDER BY ac.alert_id, ac.channel_id;

-- name: ListNotifiedChannels :many
SELECT ac.channel_id FROM alert_channels ac JOIN notification_channels c ON c.id = ac.channel_id
WHERE ac.alert_id = sqlc.arg(alert_id) AND c.enabled = true ORDER BY ac.channel_id;

-- name: InsertChannelOutbox :exec
INSERT INTO notification_outbox (id, event_id, channel_id, idempotency_key, status, attempts, next_attempt_at, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(event_id), sqlc.arg(channel_id), sqlc.arg(idempotency_key), 'pending', 0, sqlc.arg(at), sqlc.arg(at), sqlc.arg(at));

-- name: GetAlertEvent :one
SELECT e.id, e.alert_id, e.bar_t, e.fired_at, e.vals, e.late,
    a.owner_id, a.name, a.instrument_key, a.tf, a.condition, a.policy, a.rearm_ms, a.expires_at, a.enabled, a.version,
    a.created_at, a.updated_at, a.generation, a.message
FROM alert_events e JOIN alerts a ON a.id = e.alert_id
WHERE e.id = sqlc.arg(id);
