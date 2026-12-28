-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Splits and dividends; bars are adjusted for them as they are read (04-market-data §9).
CREATE TABLE corporate_actions (
    instrument_id integer          NOT NULL,
    ex_date       text             NOT NULL CHECK (length(ex_date) = 10),
    kind          text             NOT NULL CHECK (kind IN ('split', 'dividend')),
    value         double precision NOT NULL CHECK (value > 0),
    PRIMARY KEY (instrument_id, ex_date, kind)
);
