-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE instruments (
    id         integer          GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source     text COLLATE "C"  NOT NULL,
    symbol     text COLLATE "C"  NOT NULL,
    display    text             NOT NULL,
    kind       text             NOT NULL,
    base       text             NOT NULL,
    quote      text             NOT NULL,
    tick_size  double precision NOT NULL,
    lot_size   double precision NOT NULL,
    session    text             NOT NULL,
    timezone   text             NOT NULL,
    status     text             NOT NULL,
    updated_at bigint           NOT NULL,
    UNIQUE (source, symbol)
);

CREATE INDEX instruments_display ON instruments (display);

CREATE TABLE candle_coverage (
    instrument_id integer  NOT NULL,
    tf            smallint NOT NULL,
    from_t        bigint   NOT NULL,
    to_t          bigint   NOT NULL,
    PRIMARY KEY (instrument_id, tf, from_t)
);
