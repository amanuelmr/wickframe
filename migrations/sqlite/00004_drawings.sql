-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE drawings (
    id             BLOB    PRIMARY KEY CHECK (length(id) = 16),
    layout_id      BLOB    CHECK (length(layout_id) = 16),
    owner_id       BLOB    NOT NULL CHECK (length(owner_id) = 16),
    instrument_key TEXT    NOT NULL,
    tool           TEXT    NOT NULL,
    anchors        TEXT    NOT NULL CHECK (json_valid(anchors)),
    style          TEXT    NOT NULL CHECK (json_valid(style)),
    text           TEXT    NOT NULL,
    v              INTEGER NOT NULL,
    z              INTEGER NOT NULL,
    locked         INTEGER NOT NULL CHECK (locked IN (0, 1)),
    hidden         INTEGER NOT NULL CHECK (hidden IN (0, 1)),
    version        INTEGER NOT NULL CHECK (version > 0),
    updated_at     INTEGER NOT NULL
) STRICT;

CREATE INDEX drawings_owner_instrument ON drawings (owner_id, instrument_key);
CREATE INDEX drawings_layout ON drawings (layout_id);
