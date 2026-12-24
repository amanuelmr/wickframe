-- SPDX-License-Identifier: AGPL-3.0-only

-- name: ListSources :many
SELECT id, connector, name, slug, settings, credentials, enabled, version, created_at, updated_at
FROM data_sources
ORDER BY slug;

-- name: GetSource :one
SELECT id, connector, name, slug, settings, credentials, enabled, version, created_at, updated_at
FROM data_sources
WHERE id = sqlc.arg(id);

-- name: SlugConnector :many
SELECT connector FROM source_slugs WHERE slug = sqlc.arg(slug);

-- name: ReserveSlug :exec
INSERT INTO source_slugs (slug, connector) VALUES (sqlc.arg(slug), sqlc.arg(connector))
ON CONFLICT (slug) DO NOTHING;

-- An existing slug inserts nothing, which the caller reports as taken.
-- name: InsertSource :execrows
INSERT INTO data_sources (id, connector, name, slug, settings, credentials, enabled, version, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(connector), sqlc.arg(name), sqlc.arg(slug), sqlc.arg(settings), sqlc.narg(credentials),
    sqlc.arg(enabled), sqlc.arg(version), sqlc.arg(created_at), sqlc.arg(updated_at))
ON CONFLICT DO NOTHING;

-- name: UpdateSource :execrows
UPDATE data_sources
SET name = sqlc.arg(name), settings = sqlc.arg(settings), credentials = sqlc.narg(credentials), enabled = sqlc.arg(enabled),
    version = sqlc.arg(version), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND version = sqlc.arg(expected);

-- name: SourceExists :one
SELECT count(*) FROM data_sources WHERE id = sqlc.arg(id);

-- name: DeleteSource :execrows
DELETE FROM data_sources WHERE id = sqlc.arg(id);
