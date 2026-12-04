-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE candle_gaps (
    id            BLOB    PRIMARY KEY CHECK (length(id) = 16),
    instrument_id INTEGER NOT NULL,
    tf            INTEGER NOT NULL,
    from_t        INTEGER NOT NULL,
    to_t          INTEGER NOT NULL,
    reason        TEXT    NOT NULL CHECK (reason IN ('disconnect', 'source_missing', 'import_hole')),
    status        TEXT    NOT NULL CHECK (status IN ('pending', 'backfilled', 'unrecoverable')),
    updated_at    INTEGER NOT NULL
) STRICT;

CREATE INDEX candle_gaps_series ON candle_gaps (instrument_id, tf, status);
