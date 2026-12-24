-- SPDX-License-Identifier: AGPL-3.0-only

-- name: InsertToken :exec
INSERT INTO api_tokens (id, user_id, name, hash, scopes, expires_at, last_used_at, created_at, revoked_at)
VALUES (sqlc.arg(id), sqlc.arg(user_id), sqlc.arg(name), sqlc.arg(hash), sqlc.arg(scopes), sqlc.arg(expires_at), 0, sqlc.arg(created_at), 0);

-- name: ListTokens :many
SELECT id, user_id, name, scopes, expires_at, last_used_at, created_at
FROM api_tokens WHERE user_id = sqlc.arg(user_id) AND revoked_at = 0
ORDER BY created_at DESC, id DESC;

-- name: GetToken :one
SELECT id, user_id, name, hash, scopes, expires_at, last_used_at, created_at
FROM api_tokens WHERE id = sqlc.arg(id) AND revoked_at = 0;

-- name: RevokeToken :execrows
UPDATE api_tokens SET revoked_at = sqlc.arg(at)
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id) AND revoked_at = 0;

-- name: UseToken :exec
UPDATE api_tokens SET last_used_at = sqlc.arg(at) WHERE id = sqlc.arg(id);
