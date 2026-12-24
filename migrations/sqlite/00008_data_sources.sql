-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE data_sources (
    id          BLOB    PRIMARY KEY CHECK (length(id) = 16),
    connector   TEXT    NOT NULL,
    name        TEXT    NOT NULL,
    slug        TEXT    NOT NULL UNIQUE,
    settings    TEXT    NOT NULL,
    credentials TEXT,
    enabled     INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    version     INTEGER NOT NULL CHECK (version > 0),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
) STRICT;

-- Every slug ever given, with its connector: a deleted source's instruments
-- and candles keep its slug, so only the same connector may take it again.
CREATE TABLE source_slugs (
    slug      TEXT PRIMARY KEY,
    connector TEXT NOT NULL
) STRICT;
