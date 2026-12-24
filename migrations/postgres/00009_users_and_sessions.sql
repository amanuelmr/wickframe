-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE users (
    id           uuid    PRIMARY KEY,
    username     text    NOT NULL,
    username_key text    NOT NULL,
    role         text    NOT NULL CHECK (role IN ('admin', 'member')),
    status       text    NOT NULL CHECK (status IN ('active', 'setup')),
    epoch        integer NOT NULL,
    version      integer NOT NULL CHECK (version > 0),
    created_at   bigint  NOT NULL,
    updated_at   bigint  NOT NULL
);

CREATE UNIQUE INDEX users_username ON users (username_key);

-- The owner of everything made in personal mode, which first-run setup in
-- server mode claims as its admin (03 §5).
INSERT INTO users VALUES ('019b0000-0000-7000-8000-000000000001', '', '', 'admin', 'setup', 1, 1, 0, 0);

CREATE TABLE password_credentials (
    user_id      uuid    PRIMARY KEY REFERENCES users (id),
    hash         text    NOT NULL,
    failures     integer NOT NULL,
    locked_until bigint  NOT NULL,
    updated_at   bigint  NOT NULL
);

-- The scs session store (ADR-0014); expiry is Unix ms.
CREATE TABLE sessions (
    token  text   PRIMARY KEY,
    data   bytea  NOT NULL,
    expiry bigint NOT NULL
);

CREATE INDEX sessions_expiry ON sessions (expiry);
