-- SPDX-License-Identifier: AGPL-3.0-only

-- name: LayoutAccess :one
SELECT l.owner_id, s.access
FROM layouts l LEFT JOIN layout_shares s ON s.layout_id = l.id AND s.user_id = sqlc.arg(user_id)
WHERE l.id = sqlc.arg(id);

-- name: PutLayoutShare :exec
INSERT INTO layout_shares (layout_id, user_id, access, created_at)
VALUES (sqlc.arg(layout_id), sqlc.arg(user_id), sqlc.arg(access), sqlc.arg(created_at))
ON CONFLICT (layout_id, user_id) DO UPDATE SET access = excluded.access;

-- name: DeleteLayoutShare :execrows
DELETE FROM layout_shares WHERE layout_id = sqlc.arg(layout_id) AND user_id = sqlc.arg(user_id);

-- name: ListLayoutShares :many
SELECT s.user_id, u.username, s.access, s.created_at
FROM layout_shares s JOIN users u ON u.id = s.user_id
WHERE s.layout_id = sqlc.arg(layout_id)
ORDER BY u.username_key;

-- name: ListLayoutsSharedWith :many
SELECT l.id, l.name, l.owner_id, u.username, s.access, l.updated_at
FROM layout_shares s JOIN layouts l ON l.id = s.layout_id JOIN users u ON u.id = l.owner_id
WHERE s.user_id = sqlc.arg(user_id)
ORDER BY l.name_key, l.id;

-- name: WatchlistAccess :one
SELECT w.owner_id, s.access
FROM watchlists w LEFT JOIN watchlist_shares s ON s.watchlist_id = w.id AND s.user_id = sqlc.arg(user_id)
WHERE w.id = sqlc.arg(id);

-- name: PutWatchlistShare :exec
INSERT INTO watchlist_shares (watchlist_id, user_id, access, created_at)
VALUES (sqlc.arg(watchlist_id), sqlc.arg(user_id), sqlc.arg(access), sqlc.arg(created_at))
ON CONFLICT (watchlist_id, user_id) DO UPDATE SET access = excluded.access;

-- name: DeleteWatchlistShare :execrows
DELETE FROM watchlist_shares WHERE watchlist_id = sqlc.arg(watchlist_id) AND user_id = sqlc.arg(user_id);

-- name: ListWatchlistShares :many
SELECT s.user_id, u.username, s.access, s.created_at
FROM watchlist_shares s JOIN users u ON u.id = s.user_id
WHERE s.watchlist_id = sqlc.arg(watchlist_id)
ORDER BY u.username_key;

-- name: ListWatchlistsSharedWith :many
SELECT w.id, w.name, w.owner_id, u.username, s.access, w.updated_at
FROM watchlist_shares s JOIN watchlists w ON w.id = s.watchlist_id JOIN users u ON u.id = w.owner_id
WHERE s.user_id = sqlc.arg(user_id)
ORDER BY w.name_key, w.id;
