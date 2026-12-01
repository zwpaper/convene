-- name: AppendEvent :one
INSERT INTO events (
    type, entity_type, entity_id, task_id, actor_id, category, payload, created_at
) VALUES (
    ?, ?, ?, ?, ?, ?, ?, ?
)
RETURNING *;

-- name: ListTaskEvents :many
SELECT *
FROM events
WHERE task_id = CAST(sqlc.arg(task_id) AS TEXT)
  AND id > sqlc.arg(after_id)
  AND (category = sqlc.narg(category) OR sqlc.narg(category) IS NULL)
ORDER BY id ASC
LIMIT sqlc.arg(limit_count);

-- name: ListEntityEvents :many
SELECT *
FROM events
WHERE entity_type = sqlc.arg(entity_type)
  AND entity_id = sqlc.arg(entity_id)
  AND id > sqlc.arg(after_id)
  AND (category = sqlc.narg(category) OR sqlc.narg(category) IS NULL)
ORDER BY id ASC
LIMIT sqlc.arg(limit_count);
