-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- A user's identities at OpenID Connect issuers. The issuer and subject are
-- the identity, never the email (FR-USER-03); email is only shown.
CREATE TABLE oidc_identities (
    id         BLOB    PRIMARY KEY CHECK (length(id) = 16),
    user_id    BLOB    NOT NULL REFERENCES users (id),
    issuer     TEXT    NOT NULL,
    subject    TEXT    NOT NULL,
    email      TEXT    NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX oidc_identities_subject ON oidc_identities (issuer, subject);
CREATE INDEX oidc_identities_user ON oidc_identities (user_id);

-- Passkeys (FR-USER-04): credential is the WebAuthn credential as the server
-- library keeps it, as JSON; sign_count is the authenticator's counter.
CREATE TABLE passkeys (
    id            BLOB    PRIMARY KEY CHECK (length(id) = 16),
    user_id       BLOB    NOT NULL REFERENCES users (id),
    credential_id BLOB    NOT NULL,
    credential    TEXT    NOT NULL,
    sign_count    INTEGER NOT NULL,
    name          TEXT    NOT NULL,
    created_at    INTEGER NOT NULL,
    last_used_at  INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX passkeys_credential ON passkeys (credential_id);
CREATE INDEX passkeys_user ON passkeys (user_id, created_at);

-- TOTP second factors (RFC 6238): secret is sealed with the secret key;
-- last_step is the newest time step accepted, so no code is accepted twice.
CREATE TABLE totp_credentials (
    user_id    BLOB    PRIMARY KEY REFERENCES users (id),
    secret     TEXT    NOT NULL,
    enabled    INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    last_step  INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

-- hash is the SHA-256 of a recovery code, which is never stored; 0 is unused.
CREATE TABLE recovery_codes (
    user_id    BLOB    NOT NULL REFERENCES users (id),
    hash       BLOB    NOT NULL CHECK (length(hash) = 32),
    used_at    INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, hash)
) STRICT, WITHOUT ROWID;
