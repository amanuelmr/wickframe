-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Splits and dividends; bars are adjusted for them as they are read (04-market-data §9).
CREATE TABLE corporate_actions (
    instrument_id INTEGER NOT NULL,
    ex_date       TEXT    NOT NULL CHECK (length(ex_date) = 10),
    kind          TEXT    NOT NULL CHECK (kind IN ('split', 'dividend')),
    value         REAL    NOT NULL CHECK (value > 0),
    PRIMARY KEY (instrument_id, ex_date, kind)
) STRICT, WITHOUT ROWID;
