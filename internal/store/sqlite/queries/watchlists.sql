-- SPDX-License-Identifier: AGPL-3.0-only

-- name: ListWatchlists :many
SELECT id, name, version, created_at, updated_at,
    (SELECT count(*) FROM watchlist_items
     WHERE watchlist_items.watchlist_id = watchlists.id AND instrument_key IS NOT NULL) AS items
FROM watchlists
WHERE owner_id = sqlc.arg(owner_id) AND name_key > sqlc.arg(after)
ORDER BY name_key
LIMIT sqlc.arg(page_size);

-- name: GetWatchlist :one
SELECT id, name, version, created_at, updated_at
FROM watchlists
WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);

-- name: WatchlistItems :many
SELECT section, instrument_key FROM watchlist_items
WHERE watchlist_id = sqlc.arg(watchlist_id)
ORDER BY position;

-- name: WatchlistNameTaken :one
SELECT count(*) FROM watchlists
WHERE owner_id = sqlc.arg(owner_id) AND name_key = sqlc.arg(name_key) AND id <> sqlc.arg(id);

-- An existing ID inserts nothing, which the caller reports as a stale version.
-- name: InsertWatchlist :execrows
INSERT INTO watchlists (id, owner_id, name, name_key, version, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(owner_id), sqlc.arg(name), sqlc.arg(name_key), sqlc.arg(version), sqlc.arg(created_at), sqlc.arg(updated_at))
ON CONFLICT (id) DO NOTHING;

-- name: UpdateWatchlist :execrows
UPDATE watchlists
SET name = sqlc.arg(name), name_key = sqlc.arg(name_key), version = sqlc.arg(version), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id) AND version = sqlc.arg(expected);

-- name: DeleteWatchlistItems :exec
DELETE FROM watchlist_items WHERE watchlist_id = sqlc.arg(watchlist_id);

-- name: InsertWatchlistItem :exec
INSERT INTO watchlist_items (watchlist_id, position, section, instrument_key)
VALUES (sqlc.arg(watchlist_id), sqlc.arg(position), sqlc.arg(section), sqlc.arg(instrument_key));

-- name: DeleteWatchlist :execrows
DELETE FROM watchlists WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);
