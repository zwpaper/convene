-- name: CreateProject :one
INSERT INTO projects (
    id, key, name, description, created_by, created_at, updated_at
) VALUES (
    ?, ?, ?, ?, ?, ?, ?
)
RETURNING *;

-- name: GetProjectByID :one
SELECT * FROM projects WHERE id = ?;

-- name: GetProjectByKey :one
SELECT * FROM projects WHERE key = ?;

-- name: ListProjects :many
SELECT * FROM projects
WHERE (CAST(sqlc.arg(include_archived) AS BOOLEAN) OR archived_at IS NULL)
ORDER BY created_at ASC;

-- name: UpdateProject :one
UPDATE projects
SET name = ?, description = ?, updated_at = ?
WHERE id = ?
RETURNING *;

-- name: ArchiveProject :one
UPDATE projects
SET archived_at = ?, updated_at = ?
WHERE id = ?
RETURNING *;

-- name: DeleteProject :exec
DELETE FROM projects WHERE id = ?;
