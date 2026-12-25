-- SPDX-License-Identifier: AGPL-3.0-only

-- name: InsertChannel :exec
INSERT INTO notification_channels (id, owner_id, kind, name, settings, secrets, enabled, problem, version, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(owner_id), sqlc.arg(kind), sqlc.arg(name), sqlc.arg(settings), sqlc.arg(secrets), sqlc.arg(enabled),
    sqlc.arg(problem), sqlc.arg(version), sqlc.arg(created_at), sqlc.arg(updated_at));

-- name: GetChannel :one
SELECT * FROM notification_channels WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);

-- name: GetChannelByID :one
SELECT * FROM notification_channels WHERE id = sqlc.arg(id);

-- name: ListChannels :many
SELECT * FROM notification_channels WHERE owner_id = sqlc.arg(owner_id) ORDER BY id;

-- name: UpdateChannel :execrows
UPDATE notification_channels
SET name = sqlc.arg(name), settings = sqlc.arg(settings), secrets = sqlc.arg(secrets), enabled = sqlc.arg(enabled),
    version = sqlc.arg(version), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id) AND version = sqlc.arg(expected);

-- name: ChannelExists :one
SELECT count(*) FROM notification_channels WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);

-- name: DeleteChannel :execrows
DELETE FROM notification_channels WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);
