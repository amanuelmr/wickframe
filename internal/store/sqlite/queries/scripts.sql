-- SPDX-License-Identifier: AGPL-3.0-only

-- name: InsertScript :exec
INSERT INTO scripts (id, owner_id, source, declaration, disabled, version, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(owner_id), sqlc.arg(source), sqlc.arg(declaration), sqlc.arg(disabled), sqlc.arg(version),
    sqlc.arg(created_at), sqlc.arg(updated_at));

-- name: GetScript :one
SELECT * FROM scripts WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);

-- name: ListScripts :many
SELECT * FROM scripts WHERE owner_id = sqlc.arg(owner_id) ORDER BY id;

-- name: UpdateScript :execrows
UPDATE scripts
SET source = sqlc.arg(source), declaration = sqlc.arg(declaration), disabled = sqlc.arg(disabled), version = sqlc.arg(version),
    updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id) AND version = sqlc.arg(expected);

-- name: ScriptExists :one
SELECT count(*) FROM scripts WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);

-- name: DisableScript :exec
UPDATE scripts SET disabled = sqlc.arg(disabled) WHERE id = sqlc.arg(id) AND version = sqlc.arg(version);

-- name: DeleteScript :execrows
DELETE FROM scripts WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);
