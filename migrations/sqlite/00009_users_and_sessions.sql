-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE users (
    id           BLOB    PRIMARY KEY CHECK (length(id) = 16),
    username     TEXT    NOT NULL,
    username_key TEXT    NOT NULL,
    role         TEXT    NOT NULL CHECK (role IN ('admin', 'member')),
    status       TEXT    NOT NULL CHECK (status IN ('active', 'setup')),
    epoch        INTEGER NOT NULL,
    version      INTEGER NOT NULL CHECK (version > 0),
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX users_username ON users (username_key);

-- The owner of everything made in personal mode, which first-run setup in
-- server mode claims as its admin (03 §5).
INSERT INTO users VALUES (X'019b0000000070008000000000000001', '', '', 'admin', 'setup', 1, 1, 0, 0);

CREATE TABLE password_credentials (
    user_id      BLOB    PRIMARY KEY REFERENCES users (id),
    hash         TEXT    NOT NULL,
    failures     INTEGER NOT NULL,
    locked_until INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
) STRICT;

-- The scs session store (ADR-0014); expiry is Unix ms.
CREATE TABLE sessions (
    token  TEXT    PRIMARY KEY,
    data   BLOB    NOT NULL,
    expiry INTEGER NOT NULL
) STRICT;

CREATE INDEX sessions_expiry ON sessions (expiry);
