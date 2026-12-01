-- name: NextTaskNumber :one
UPDATE task_number_seq
SET last = last + 1
WHERE id = 1
RETURNING last;

-- name: CreateTask :one
INSERT INTO tasks (
    id, number, project_id, parent_task_id, title, description, status, priority,
    assignee_id, due_at, start_at, position, version,
    created_by, updated_by, created_at, updated_at, completed_at
) VALUES (
    ?, ?, ?, ?, ?, ?, ?, ?,
    ?, ?, ?, ?, 1,
    ?, ?, ?, ?, ?
)
RETURNING *;

-- name: GetTaskByID :one
SELECT * FROM tasks WHERE id = ? AND deleted_at IS NULL;

-- name: GetTaskByIDIncludeDeleted :one
SELECT * FROM tasks WHERE id = ?;

-- name: GetTaskByNumber :one
SELECT * FROM tasks WHERE number = ? AND deleted_at IS NULL;

-- name: GetTaskByNumberIncludeDeleted :one
SELECT * FROM tasks WHERE number = ?;

-- name: UpdateTaskOCC :one
UPDATE tasks
SET
    parent_task_id = ?,
    title = ?,
    description = ?,
    status = ?,
    priority = ?,
    assignee_id = ?,
    due_at = ?,
    start_at = ?,
    position = ?,
    version = version + 1,
    updated_by = ?,
    updated_at = ?,
    completed_at = ?
WHERE id = ? AND version = ? AND deleted_at IS NULL
RETURNING *;

-- name: SoftDeleteTask :one
UPDATE tasks
SET
    deleted_at = ?,
    updated_by = ?,
    updated_at = ?,
    version = version + 1
WHERE id = ? AND version = ? AND deleted_at IS NULL
RETURNING *;

-- name: RestoreTask :one
UPDATE tasks
SET
    deleted_at = NULL,
    version = version + 1,
    updated_by = ?,
    updated_at = ?
WHERE id = ? AND version = ? AND deleted_at IS NOT NULL
RETURNING *;

-- name: GetMaxTaskPosition :one
SELECT CAST(COALESCE(MAX(position), 0.0) AS REAL) AS max_position
FROM tasks
WHERE project_id = ? AND status = ? AND deleted_at IS NULL;

-- name: GetMinTaskPosition :one
SELECT CAST(COALESCE(MIN(position), 0.0) AS REAL) AS min_position
FROM tasks
WHERE project_id = ? AND status = ? AND deleted_at IS NULL;

-- name: ListTaskPositions :many
SELECT id, position
FROM tasks
WHERE project_id = ? AND status = ? AND deleted_at IS NULL
ORDER BY position ASC, id ASC;

-- name: UpdateTaskPosition :one
UPDATE tasks
SET
    position = ?,
    status = ?,
    version = version + 1,
    updated_by = ?,
    updated_at = ?
WHERE id = ? AND version = ? AND deleted_at IS NULL
RETURNING *;

-- name: UpsertLabel :one
INSERT INTO labels (id, name, color, created_at)
VALUES (?, ?, ?, ?)
ON CONFLICT(name) DO UPDATE SET
    color = COALESCE(excluded.color, labels.color)
RETURNING *;

-- name: GetLabelByID :one
SELECT * FROM labels WHERE id = ?;

-- name: GetLabelByName :one
SELECT * FROM labels WHERE name = ?;

-- name: ListLabels :many
SELECT * FROM labels ORDER BY name ASC;

-- name: UpdateLabel :one
UPDATE labels
SET name = ?, color = ?
WHERE id = ?
RETURNING *;

-- name: DeleteLabel :execrows
DELETE FROM labels WHERE id = ?;

-- name: AttachTaskLabel :execrows
INSERT INTO task_labels (task_id, label_id) VALUES (?, ?)
ON CONFLICT DO NOTHING;

-- name: DetachTaskLabel :execrows
DELETE FROM task_labels WHERE task_id = ? AND label_id = ?;

-- name: ListTaskLabels :many
SELECT l.*
FROM labels l
JOIN task_labels tl ON tl.label_id = l.id
WHERE tl.task_id = ?
ORDER BY l.name ASC;

-- name: AddTaskDependency :execrows
INSERT INTO task_dependencies (task_id, depends_on_task_id, created_at)
VALUES (?, ?, ?)
ON CONFLICT DO NOTHING;

-- name: RemoveTaskDependency :execrows
DELETE FROM task_dependencies
WHERE task_id = ? AND depends_on_task_id = ?;

-- name: ListTaskDependencies :many
SELECT t.*
FROM tasks t
JOIN task_dependencies td ON td.depends_on_task_id = t.id
WHERE td.task_id = ? AND t.deleted_at IS NULL
ORDER BY t.number ASC;

-- name: ListTaskDependents :many
SELECT t.*
FROM tasks t
JOIN task_dependencies td ON td.task_id = t.id
WHERE td.depends_on_task_id = ? AND t.deleted_at IS NULL
ORDER BY t.number ASC;

-- name: CheckDependencyCycle :one
WITH RECURSIVE reachable AS (
    SELECT td.depends_on_task_id AS id
    FROM task_dependencies td
    WHERE td.task_id = sqlc.arg(depends_on_task_id)
    UNION
    SELECT td.depends_on_task_id AS id
    FROM task_dependencies td
    JOIN reachable r ON td.task_id = r.id
)
SELECT EXISTS (
    SELECT 1
    WHERE CAST(sqlc.arg(task_id) AS TEXT) = CAST(sqlc.arg(depends_on_task_id) AS TEXT)
    UNION ALL
    SELECT 1
    FROM reachable
    WHERE id = sqlc.arg(task_id)
) AS has_cycle;

-- name: IsTaskBlocked :one
SELECT EXISTS (
    SELECT 1
    FROM task_dependencies td
    JOIN tasks dep ON dep.id = td.depends_on_task_id
    WHERE td.task_id = ?
      AND dep.deleted_at IS NULL
      AND dep.status NOT IN ('done', 'cancelled')
) AS is_blocked;

-- name: CheckParentTaskCycle :one
WITH RECURSIVE ancestors AS (
    SELECT t.parent_task_id AS id
    FROM tasks t
    WHERE t.id = sqlc.arg(parent_task_id)
      AND t.parent_task_id IS NOT NULL
    UNION
    SELECT t.parent_task_id AS id
    FROM tasks t
    JOIN ancestors a ON t.id = a.id
    WHERE t.parent_task_id IS NOT NULL
)
SELECT EXISTS (
    SELECT 1
    WHERE CAST(sqlc.arg(task_id) AS TEXT) = CAST(sqlc.arg(parent_task_id) AS TEXT)
    UNION ALL
    SELECT 1
    FROM ancestors
    WHERE id = sqlc.arg(task_id)
) AS has_cycle;

-- name: ListSubtasks :many
SELECT *
FROM tasks
WHERE parent_task_id = ? AND deleted_at IS NULL
ORDER BY position ASC, number ASC;
