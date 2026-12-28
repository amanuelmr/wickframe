-- SPDX-License-Identifier: AGPL-3.0-only

-- name: GetOIDCIdentity :one
SELECT id, user_id, issuer, subject, email, created_at
FROM oidc_identities WHERE issuer = sqlc.arg(issuer) AND subject = sqlc.arg(subject);

-- name: ListOIDCIdentities :many
SELECT id, user_id, issuer, subject, email, created_at
FROM oidc_identities WHERE user_id = sqlc.arg(user_id)
ORDER BY created_at, id;

-- name: InsertOIDCIdentity :exec
INSERT INTO oidc_identities (id, user_id, issuer, subject, email, created_at)
VALUES (sqlc.arg(id), sqlc.arg(user_id), sqlc.arg(issuer), sqlc.arg(subject), sqlc.arg(email), sqlc.arg(created_at));

-- name: CountOIDCIdentities :one
SELECT count(*) FROM oidc_identities WHERE issuer = sqlc.arg(issuer) AND subject = sqlc.arg(subject);

-- name: DeleteOIDCIdentity :execrows
DELETE FROM oidc_identities WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id);

-- name: ListPasskeys :many
SELECT id, user_id, credential_id, credential, sign_count, name, created_at, last_used_at
FROM passkeys WHERE user_id = sqlc.arg(user_id)
ORDER BY created_at, id;

-- name: GetPasskeyByCredential :one
SELECT id, user_id, credential_id, credential, sign_count, name, created_at, last_used_at
FROM passkeys WHERE credential_id = sqlc.arg(credential_id);

-- name: CountPasskeysByCredential :one
SELECT count(*) FROM passkeys WHERE credential_id = sqlc.arg(credential_id);

-- name: InsertPasskey :exec
INSERT INTO passkeys (id, user_id, credential_id, credential, sign_count, name, created_at, last_used_at)
VALUES (sqlc.arg(id), sqlc.arg(user_id), sqlc.arg(credential_id), sqlc.arg(credential), sqlc.arg(sign_count), sqlc.arg(name), sqlc.arg(created_at), 0);

-- name: UsePasskey :execrows
UPDATE passkeys SET sign_count = sqlc.arg(sign_count), credential = sqlc.arg(credential), last_used_at = sqlc.arg(at)
WHERE id = sqlc.arg(id) AND sign_count = sqlc.arg(previous);

-- name: RenamePasskey :execrows
UPDATE passkeys SET name = sqlc.arg(name) WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id);

-- name: DeletePasskey :execrows
DELETE FROM passkeys WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id);

-- name: GetTOTP :one
SELECT user_id, secret, enabled, last_step, updated_at FROM totp_credentials WHERE user_id = sqlc.arg(user_id);

-- name: SetTOTP :exec
INSERT INTO totp_credentials (user_id, secret, enabled, last_step, updated_at)
VALUES (sqlc.arg(user_id), sqlc.arg(secret), sqlc.arg(enabled), sqlc.arg(last_step), sqlc.arg(updated_at))
ON CONFLICT (user_id) DO UPDATE SET secret = excluded.secret, enabled = excluded.enabled, last_step = excluded.last_step, updated_at = excluded.updated_at;

-- name: UseTOTPStep :execrows
UPDATE totp_credentials SET last_step = sqlc.arg(step)
WHERE user_id = sqlc.arg(user_id) AND last_step < sqlc.arg(step);

-- name: DeleteTOTP :exec
DELETE FROM totp_credentials WHERE user_id = sqlc.arg(user_id);

-- name: DeleteRecoveryCodes :exec
DELETE FROM recovery_codes WHERE user_id = sqlc.arg(user_id);

-- name: InsertRecoveryCode :exec
INSERT INTO recovery_codes (user_id, hash, used_at, created_at) VALUES (sqlc.arg(user_id), sqlc.arg(hash), 0, sqlc.arg(created_at));

-- name: UseRecoveryCode :execrows
UPDATE recovery_codes SET used_at = sqlc.arg(at)
WHERE user_id = sqlc.arg(user_id) AND hash = sqlc.arg(hash) AND used_at = 0;

-- name: CountRecoveryCodes :one
SELECT count(*) FROM recovery_codes WHERE user_id = sqlc.arg(user_id) AND used_at = 0;
