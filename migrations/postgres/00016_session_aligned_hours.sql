-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Bars of an hour or longer in a session market now count from its 9:30 open
-- (03-domain-model §2.5), so the source bars cached at 1h to 12h (tf 6 to 10)
-- for those instruments are on the old UTC alignment. They go, with their
-- coverage and gaps, so the history cache fetches them again; imported bars stay.
DELETE FROM candles
WHERE tf BETWEEN 6 AND 10 AND imported = false
  AND instrument_id IN (SELECT id FROM instruments WHERE session IN ('us_equities', 'us_equities_extended'));
DELETE FROM candle_coverage
WHERE tf BETWEEN 6 AND 10
  AND instrument_id IN (SELECT id FROM instruments WHERE session IN ('us_equities', 'us_equities_extended'));
DELETE FROM candle_gaps
WHERE tf BETWEEN 6 AND 10
  AND instrument_id IN (SELECT id FROM instruments WHERE session IN ('us_equities', 'us_equities_extended'));
