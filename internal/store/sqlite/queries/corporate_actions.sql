-- SPDX-License-Identifier: AGPL-3.0-only

-- name: CorporateActions :many
SELECT ex_date, kind, value
FROM corporate_actions
WHERE instrument_id = sqlc.arg(instrument_id)
ORDER BY ex_date, kind;

-- name: DeleteCorporateActions :exec
DELETE FROM corporate_actions WHERE instrument_id = sqlc.arg(instrument_id);

-- name: InsertCorporateAction :exec
INSERT INTO corporate_actions (instrument_id, ex_date, kind, value)
VALUES (sqlc.arg(instrument_id), sqlc.arg(ex_date), sqlc.arg(kind), sqlc.arg(value));
