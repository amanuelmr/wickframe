-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE instruments (
    id         INTEGER PRIMARY KEY,
    source     TEXT    NOT NULL,
    symbol     TEXT    NOT NULL,
    display    TEXT    NOT NULL,
    kind       TEXT    NOT NULL,
    base       TEXT    NOT NULL,
    quote      TEXT    NOT NULL,
    tick_size  REAL    NOT NULL,
    lot_size   REAL    NOT NULL,
    session    TEXT    NOT NULL,
    timezone   TEXT    NOT NULL,
    status     TEXT    NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE (source, symbol)
) STRICT;

CREATE INDEX instruments_display ON instruments (display);

CREATE TABLE candle_coverage (
    instrument_id INTEGER NOT NULL,
    tf            INTEGER NOT NULL,
    from_t        INTEGER NOT NULL,
    to_t          INTEGER NOT NULL,
    PRIMARY KEY (instrument_id, tf, from_t)
) STRICT, WITHOUT ROWID;
