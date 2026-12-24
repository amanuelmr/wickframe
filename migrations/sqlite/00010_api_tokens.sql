-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- hash is the SHA-256 of the token's secret, which is never stored; scopes is
-- comma-separated; 0 is never for the times.
CREATE TABLE api_tokens (
    id           BLOB    PRIMARY KEY CHECK (length(id) = 16),
    user_id      BLOB    NOT NULL REFERENCES users (id),
    name         TEXT    NOT NULL,
    hash         BLOB    NOT NULL CHECK (length(hash) = 32),
    scopes       TEXT    NOT NULL,
    expires_at   INTEGER NOT NULL,
    last_used_at INTEGER NOT NULL,
    created_at   INTEGER NOT NULL,
    revoked_at   INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX api_tokens_hash ON api_tokens (hash);
CREATE INDEX api_tokens_user ON api_tokens (user_id, created_at);
