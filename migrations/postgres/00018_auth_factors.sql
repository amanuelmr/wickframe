-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- A user's identities at OpenID Connect issuers. The issuer and subject are
-- the identity, never the email (FR-USER-03); email is only shown.
CREATE TABLE oidc_identities (
    id         uuid   PRIMARY KEY,
    user_id    uuid   NOT NULL REFERENCES users (id),
    issuer     text   NOT NULL,
    subject    text   NOT NULL,
    email      text   NOT NULL,
    created_at bigint NOT NULL
);

CREATE UNIQUE INDEX oidc_identities_subject ON oidc_identities (issuer, subject);
CREATE INDEX oidc_identities_user ON oidc_identities (user_id);

-- Passkeys (FR-USER-04): credential is the WebAuthn credential as the server
-- library keeps it, as JSON; sign_count is the authenticator's counter.
CREATE TABLE passkeys (
    id            uuid   PRIMARY KEY,
    user_id       uuid   NOT NULL REFERENCES users (id),
    credential_id bytea  NOT NULL,
    credential    text   NOT NULL,
    sign_count    bigint NOT NULL,
    name          text   NOT NULL,
    created_at    bigint NOT NULL,
    last_used_at  bigint NOT NULL
);

CREATE UNIQUE INDEX passkeys_credential ON passkeys (credential_id);
CREATE INDEX passkeys_user ON passkeys (user_id, created_at);

-- TOTP second factors (RFC 6238): secret is sealed with the secret key;
-- last_step is the newest time step accepted, so no code is accepted twice.
CREATE TABLE totp_credentials (
    user_id    uuid    PRIMARY KEY REFERENCES users (id),
    secret     text    NOT NULL,
    enabled    boolean NOT NULL,
    last_step  bigint  NOT NULL,
    updated_at bigint  NOT NULL
);

-- hash is the SHA-256 of a recovery code, which is never stored; 0 is unused.
CREATE TABLE recovery_codes (
    user_id    uuid   NOT NULL REFERENCES users (id),
    hash       bytea  NOT NULL CHECK (length(hash) = 32),
    used_at    bigint NOT NULL,
    created_at bigint NOT NULL,
    PRIMARY KEY (user_id, hash)
);
