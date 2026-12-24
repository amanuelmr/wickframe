-- SPDX-License-Identifier: AGPL-3.0-only

-- An empty instrument_key lists every instrument's.
-- name: ListDrawings :many
SELECT id, instrument_key, tool, anchors, style, text, v, z, locked, hidden, version, updated_at
FROM drawings
WHERE owner_id = sqlc.arg(owner_id) AND layout_id = sqlc.arg(layout_id)
    AND (CAST(sqlc.arg(instrument_key) AS TEXT) = '' OR instrument_key = sqlc.arg(instrument_key))
ORDER BY instrument_key, z, id;

-- An existing ID inserts nothing, which the caller reports as a stale version.
-- name: InsertDrawing :execrows
INSERT INTO drawings (id, layout_id, owner_id, instrument_key, tool, anchors, style, text, v, z, locked, hidden, version, updated_at)
VALUES (
    sqlc.arg(id), sqlc.arg(layout_id), sqlc.arg(owner_id), sqlc.arg(instrument_key), sqlc.arg(tool), sqlc.arg(anchors), sqlc.arg(style),
    sqlc.arg(text), sqlc.arg(v), sqlc.arg(z), sqlc.arg(locked), sqlc.arg(hidden), sqlc.arg(version), sqlc.arg(updated_at)
)
ON CONFLICT (id) DO NOTHING;

-- name: UpdateDrawing :execrows
UPDATE drawings
SET tool = sqlc.arg(tool), anchors = sqlc.arg(anchors), style = sqlc.arg(style),
    text = sqlc.arg(text), v = sqlc.arg(v), z = sqlc.arg(z), locked = sqlc.arg(locked), hidden = sqlc.arg(hidden),
    version = sqlc.arg(version), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id) AND layout_id = sqlc.arg(layout_id)
    AND instrument_key = sqlc.arg(instrument_key) AND version = sqlc.arg(expected);

-- name: DeleteDrawing :execrows
DELETE FROM drawings
WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id) AND layout_id = sqlc.arg(layout_id)
    AND instrument_key = sqlc.arg(instrument_key) AND version = sqlc.arg(expected);

-- name: CopyDrawings :many
SELECT id, instrument_key, tool, anchors, style, text, v, z, locked, hidden
FROM drawings
WHERE owner_id = sqlc.arg(owner_id) AND layout_id = sqlc.arg(layout_id);
