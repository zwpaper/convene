-- name: AppendEvent :one
INSERT INTO events (
    type, entity_type, entity_id, task_id, actor_id, category, payload, created_at, parent_event_id
) VALUES (
    ?, ?, ?, ?, ?, ?, ?, ?, ?
)
RETURNING *;

-- name: GetEventByID :one
SELECT * FROM events WHERE id = ?;

-- name: GetLatestTaskEventID :one
SELECT CAST(COALESCE(MAX(id), 0) AS INTEGER) AS latest_id
FROM events
WHERE task_id = ?;

-- name: UpdateCommentEvent :one
UPDATE events
SET payload = ?, edited_at = ?
WHERE id = ? AND task_id = ? AND category = 'comment' AND deleted_at IS NULL
RETURNING *;

-- name: SoftDeleteCommentEvent :one
UPDATE events
SET payload = ?, deleted_at = ?
WHERE id = ? AND task_id = ? AND category = 'comment' AND deleted_at IS NULL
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
