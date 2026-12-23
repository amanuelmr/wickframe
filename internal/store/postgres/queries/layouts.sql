-- SPDX-License-Identifier: AGPL-3.0-only

-- name: ListLayouts :many
SELECT id, name, doc, schema_version, is_default, version, created_at, updated_at,
    (SELECT count(*) FROM drawings WHERE drawings.layout_id = layouts.id) AS drawings
FROM layouts
WHERE layouts.owner_id = sqlc.arg(owner_id) AND name_key > sqlc.arg(after)
ORDER BY name_key
LIMIT sqlc.arg(page_size);

-- name: GetLayout :one
SELECT id, name, doc, schema_version, is_default, version, created_at, updated_at,
    (SELECT count(*) FROM drawings WHERE drawings.layout_id = layouts.id) AS drawings
FROM layouts
WHERE layouts.id = sqlc.arg(id) AND layouts.owner_id = sqlc.arg(owner_id);

-- name: CountLayouts :one
SELECT count(*) FROM layouts WHERE owner_id = sqlc.arg(owner_id);

-- name: NameTaken :one
SELECT count(*) FROM layouts
WHERE owner_id = sqlc.arg(owner_id) AND name_key = sqlc.arg(name_key) AND id <> sqlc.arg(id);

-- An existing ID inserts nothing, which the caller reports as a stale version.
-- name: InsertLayout :execrows
INSERT INTO layouts (id, owner_id, name, name_key, doc, schema_version, is_default, version, created_at, updated_at)
VALUES (
    sqlc.arg(id), sqlc.arg(owner_id), sqlc.arg(name), sqlc.arg(name_key), sqlc.arg(doc), sqlc.arg(schema_version),
    sqlc.arg(is_default), sqlc.arg(version), sqlc.arg(created_at), sqlc.arg(updated_at)
)
ON CONFLICT (id) DO NOTHING;

-- name: UpdateLayout :execrows
UPDATE layouts
SET name = sqlc.arg(name), name_key = sqlc.arg(name_key), doc = sqlc.arg(doc), schema_version = sqlc.arg(schema_version),
    is_default = sqlc.arg(is_default), version = sqlc.arg(version), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id) AND version = sqlc.arg(expected);

-- name: ClearDefault :exec
UPDATE layouts SET is_default = false WHERE owner_id = sqlc.arg(owner_id) AND is_default = true;

-- name: DefaultNewest :exec
UPDATE layouts SET is_default = true
WHERE id = (SELECT newest.id FROM layouts newest WHERE newest.owner_id = sqlc.arg(owner_id) ORDER BY newest.updated_at DESC, newest.id DESC LIMIT 1);

-- name: DeleteLayoutDrawings :exec
DELETE FROM drawings WHERE drawings.owner_id = sqlc.arg(owner_id) AND drawings.layout_id = sqlc.arg(layout_id);

-- name: DeleteLayout :execrows
DELETE FROM layouts WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);
