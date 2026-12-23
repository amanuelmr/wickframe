-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE watchlists (
    id         BLOB    PRIMARY KEY CHECK (length(id) = 16),
    owner_id   BLOB    NOT NULL CHECK (length(owner_id) = 16),
    name       TEXT    NOT NULL,
    name_key   TEXT    NOT NULL,
    version    INTEGER NOT NULL CHECK (version > 0),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX watchlists_owner_name ON watchlists (owner_id, name_key);

-- A row without an instrument is the header of a section.
CREATE TABLE watchlist_items (
    watchlist_id   BLOB    NOT NULL,
    position       INTEGER NOT NULL,
    section        TEXT    NOT NULL,
    instrument_key TEXT,
    PRIMARY KEY (watchlist_id, position)
) STRICT;

CREATE UNIQUE INDEX watchlist_items_section_instrument ON watchlist_items (watchlist_id, section, instrument_key);
