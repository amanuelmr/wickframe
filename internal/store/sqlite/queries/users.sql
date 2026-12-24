-- SPDX-License-Identifier: AGPL-3.0-only

-- name: GetUser :one
SELECT id, username, role, status, epoch, version, created_at, updated_at
FROM users WHERE id = sqlc.arg(id);

-- name: GetUserByName :one
SELECT u.id, u.username, u.role, u.status, u.epoch, u.version, u.created_at, u.updated_at,
    p.hash, p.failures, p.locked_until
FROM users u JOIN password_credentials p ON p.user_id = u.id
WHERE u.username_key = sqlc.arg(username_key) AND u.status = 'active';

-- name: ListUsers :many
SELECT id, username, role, status, epoch, version, created_at, updated_at
FROM users WHERE status = 'active'
ORDER BY username_key;

-- name: CountAdmins :one
SELECT count(*) FROM users WHERE role = 'admin' AND status = 'active';

-- name: UsernameTaken :one
SELECT count(*) FROM users WHERE username_key = sqlc.arg(username_key) AND id <> sqlc.arg(id);

-- name: InsertUser :exec
INSERT INTO users (id, username, username_key, role, status, epoch, version, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(username), sqlc.arg(username_key), sqlc.arg(role), sqlc.arg(status), sqlc.arg(epoch), sqlc.arg(version), sqlc.arg(created_at), sqlc.arg(updated_at));

-- name: ClaimUser :execrows
UPDATE users
SET username = sqlc.arg(username), username_key = sqlc.arg(username_key), role = sqlc.arg(role), status = 'active',
    epoch = sqlc.arg(epoch), version = sqlc.arg(version), created_at = sqlc.arg(created_at), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND status = 'setup';

-- name: UpdateUser :execrows
UPDATE users
SET role = sqlc.arg(role), status = sqlc.arg(status), epoch = sqlc.arg(epoch), version = sqlc.arg(version), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND version = sqlc.arg(expected);

-- name: UserExists :one
SELECT count(*) FROM users WHERE id = sqlc.arg(id);

-- name: SetPassword :exec
INSERT INTO password_credentials (user_id, hash, failures, locked_until, updated_at)
VALUES (sqlc.arg(user_id), sqlc.arg(hash), 0, 0, sqlc.arg(updated_at))
ON CONFLICT (user_id) DO UPDATE SET hash = excluded.hash, failures = 0, locked_until = 0, updated_at = excluded.updated_at;

-- name: RecordFailure :one
UPDATE password_credentials SET failures = failures + 1
WHERE user_id = sqlc.arg(user_id)
RETURNING failures;

-- name: Lock :exec
UPDATE password_credentials SET locked_until = max(locked_until, CAST(sqlc.arg(until) AS INTEGER))
WHERE user_id = sqlc.arg(user_id);

-- name: FindSession :one
SELECT data FROM sessions WHERE token = sqlc.arg(token) AND expiry > sqlc.arg(now);

-- name: CommitSession :exec
INSERT INTO sessions (token, data, expiry) VALUES (sqlc.arg(token), sqlc.arg(data), sqlc.arg(expiry))
ON CONFLICT (token) DO UPDATE SET data = excluded.data, expiry = excluded.expiry;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token = sqlc.arg(token);

-- name: DeleteExpiredSessions :execrows
DELETE FROM sessions WHERE expiry <= sqlc.arg(now);
