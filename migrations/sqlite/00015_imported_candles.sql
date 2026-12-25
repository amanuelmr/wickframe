-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- An imported candle is never replaced by a source's (04-market-data §6.1).
ALTER TABLE candles ADD COLUMN imported INTEGER NOT NULL DEFAULT 0 CHECK (imported IN (0, 1));
