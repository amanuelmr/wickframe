-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE data_sources (
    id          uuid    PRIMARY KEY,
    connector   text    NOT NULL,
    name        text    NOT NULL,
    slug        text    NOT NULL UNIQUE,
    settings    jsonb   NOT NULL,
    credentials text,
    enabled     boolean NOT NULL,
    version     integer NOT NULL CHECK (version > 0),
    created_at  bigint  NOT NULL,
    updated_at  bigint  NOT NULL
);

-- Every slug ever given, with its connector: a deleted source's instruments
-- and candles keep its slug, so only the same connector may take it again.
CREATE TABLE source_slugs (
    slug      text PRIMARY KEY,
    connector text NOT NULL
);
