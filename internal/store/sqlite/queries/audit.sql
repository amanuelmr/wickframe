-- SPDX-License-Identifier: AGPL-3.0-only

-- name: AppendAudit :exec
INSERT INTO audit_log (id, at, actor_id, action, target, ip, user_agent, outcome, detail)
VALUES (sqlc.arg(id), sqlc.arg(at), sqlc.narg(actor_id), sqlc.arg(action), sqlc.arg(target), sqlc.arg(ip), sqlc.arg(user_agent), sqlc.arg(outcome), sqlc.arg(detail));

-- name: ListAudit :many
SELECT id, at, actor_id, action, target, ip, user_agent, outcome, detail
FROM audit_log WHERE id < sqlc.arg(before)
ORDER BY id DESC
LIMIT sqlc.arg(page_size);
