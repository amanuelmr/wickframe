-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- hash is the SHA-256 of the token's secret, which is never stored; scopes is
-- comma-separated; 0 is never for the times.
CREATE TABLE api_tokens (
    id           uuid    PRIMARY KEY,
    user_id      uuid    NOT NULL REFERENCES users (id),
    name         text    NOT NULL,
    hash         bytea   NOT NULL CHECK (length(hash) = 32),
    scopes       text    NOT NULL,
    expires_at   bigint  NOT NULL,
    last_used_at bigint  NOT NULL,
    created_at   bigint  NOT NULL,
    revoked_at   bigint  NOT NULL
);

CREATE UNIQUE INDEX api_tokens_hash ON api_tokens (hash);
CREATE INDEX api_tokens_user ON api_tokens (user_id, created_at);
