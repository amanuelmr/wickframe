-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE watchlists (
    id         uuid    PRIMARY KEY,
    owner_id   uuid    NOT NULL,
    name       text    NOT NULL,
    name_key   text    NOT NULL,
    version    integer NOT NULL CHECK (version > 0),
    created_at bigint  NOT NULL,
    updated_at bigint  NOT NULL
);

CREATE UNIQUE INDEX watchlists_owner_name ON watchlists (owner_id, name_key);

-- A row without an instrument is the header of a section.
CREATE TABLE watchlist_items (
    watchlist_id   uuid    NOT NULL,
    position       integer NOT NULL,
    section        text    NOT NULL,
    instrument_key text,
    PRIMARY KEY (watchlist_id, position)
);

CREATE UNIQUE INDEX watchlist_items_section_instrument ON watchlist_items (watchlist_id, section, instrument_key);
