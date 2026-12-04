-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE candle_gaps (
    id            uuid     PRIMARY KEY,
    instrument_id integer  NOT NULL,
    tf            smallint NOT NULL,
    from_t        bigint   NOT NULL,
    to_t          bigint   NOT NULL,
    reason        text     NOT NULL CHECK (reason IN ('disconnect', 'source_missing', 'import_hole')),
    status        text     NOT NULL CHECK (status IN ('pending', 'backfilled', 'unrecoverable')),
    updated_at    bigint   NOT NULL
);

CREATE INDEX candle_gaps_series ON candle_gaps (instrument_id, tf, status);
