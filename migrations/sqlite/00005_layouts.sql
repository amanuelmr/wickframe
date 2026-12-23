-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE layouts (
    id             BLOB    PRIMARY KEY CHECK (length(id) = 16),
    owner_id       BLOB    NOT NULL CHECK (length(owner_id) = 16),
    name           TEXT    NOT NULL,
    name_key       TEXT    NOT NULL,
    doc            TEXT    NOT NULL CHECK (json_valid(doc)),
    schema_version INTEGER NOT NULL,
    is_default     INTEGER NOT NULL CHECK (is_default IN (0, 1)),
    version        INTEGER NOT NULL CHECK (version > 0),
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX layouts_owner_name ON layouts (owner_id, name_key);
CREATE UNIQUE INDEX layouts_owner_default ON layouts (owner_id) WHERE is_default = 1;
CREATE INDEX layouts_owner_updated ON layouts (owner_id, updated_at);

DROP INDEX drawings_owner_instrument;
DROP INDEX drawings_layout;
CREATE INDEX drawings_layout_instrument ON drawings (layout_id, instrument_key);
