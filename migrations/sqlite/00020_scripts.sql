-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Users' scripts (ADR-0018). declaration is the JSON of what the source
-- declares, kept so listing scripts runs none of them; disabled is why the
-- script stopped at this version, or ''.
CREATE TABLE scripts (
    id          BLOB    PRIMARY KEY CHECK (length(id) = 16),
    owner_id    BLOB    NOT NULL CHECK (length(owner_id) = 16),
    source      TEXT    NOT NULL,
    declaration TEXT    NOT NULL,
    disabled    TEXT    NOT NULL,
    version     INTEGER NOT NULL CHECK (version > 0),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
) STRICT;

CREATE INDEX scripts_owner ON scripts (owner_id, id);
