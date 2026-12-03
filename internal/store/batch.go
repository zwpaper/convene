package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

func dedupNonEmpty(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func makeInPlaceholders(ids []string) (string, []any) {
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	return strings.Join(placeholders, ","), args
}

// GetActorDetailsMap batch-loads actor+principal details for the given actor IDs in one query.
func GetActorDetailsMap(ctx context.Context, q *sqlcgen.Queries, actorIDs []string) (map[string]sqlcgen.ListActorDetailsByIDsRow, error) {
	unique := dedupNonEmpty(actorIDs)
	out := make(map[string]sqlcgen.ListActorDetailsByIDsRow, len(unique))
	if len(unique) == 0 {
		return out, nil
	}
	rows, err := q.ListActorDetailsByIDs(ctx, unique)
	if err != nil {
		return nil, fmt.Errorf("store: list actor details: %w", err)
	}
	for _, r := range rows {
		out[r.ID] = r
	}
	return out, nil
}

// GetTaskNumbersByIDs batch-loads task numbers for the given task IDs (including soft-deleted tasks).
func (s *Store) GetTaskNumbersByIDs(ctx context.Context, ids []string) (map[string]int64, error) {
	unique := dedupNonEmpty(ids)
	out := make(map[string]int64, len(unique))
	if len(unique) == 0 {
		return out, nil
	}

	inClause, args := makeInPlaceholders(unique)
	query := fmt.Sprintf(`SELECT id, number FROM tasks WHERE id IN (%s)`, inClause)

	rows, err := s.ReadDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: batch get task numbers: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id string
		var num int64
		if err := rows.Scan(&id, &num); err != nil {
			return nil, fmt.Errorf("store: scan task number: %w", err)
		}
		out[id] = num
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate task numbers: %w", err)
	}
	return out, nil
}

// GetLatestTaskEventIDs batch-loads MAX(id) from events for each task ID.
func (s *Store) GetLatestTaskEventIDs(ctx context.Context, taskIDs []string) (map[string]int64, error) {
	unique := dedupNonEmpty(taskIDs)
	out := make(map[string]int64, len(unique))
	if len(unique) == 0 {
		return out, nil
	}

	inClause, args := makeInPlaceholders(unique)
	query := fmt.Sprintf(`SELECT task_id, CAST(COALESCE(MAX(id), 0) AS INTEGER) AS latest_id
FROM events
WHERE task_id IN (%s)
GROUP BY task_id`, inClause)

	rows, err := s.ReadDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: batch latest event ids: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var tid string
		var latestID int64
		if err := rows.Scan(&tid, &latestID); err != nil {
			return nil, fmt.Errorf("store: scan latest event id: %w", err)
		}
		out[tid] = latestID
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate latest event ids: %w", err)
	}
	return out, nil
}

// ListBlockedTaskIDs batch-checks which of the given task IDs are currently blocked
// by at least one non-deleted, non-terminal dependency.
func (s *Store) ListBlockedTaskIDs(ctx context.Context, taskIDs []string) (map[string]bool, error) {
	unique := dedupNonEmpty(taskIDs)
	out := make(map[string]bool, len(unique))
	if len(unique) == 0 {
		return out, nil
	}

	inClause, args := makeInPlaceholders(unique)
	query := fmt.Sprintf(`SELECT DISTINCT td.task_id
FROM task_dependencies td
JOIN tasks dep ON dep.id = td.depends_on_task_id
WHERE td.task_id IN (%s)
  AND dep.deleted_at IS NULL
  AND dep.status NOT IN ('done', 'cancelled')`, inClause)

	rows, err := s.ReadDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: batch list blocked task ids: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var taskID string
		if err := rows.Scan(&taskID); err != nil {
			return nil, fmt.Errorf("store: scan blocked task id: %w", err)
		}
		out[taskID] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate blocked task ids: %w", err)
	}
	return out, nil
}

// ListLabelsByTaskIDs batch-loads labels attached to the given task IDs.
func (s *Store) ListLabelsByTaskIDs(ctx context.Context, taskIDs []string) (map[string][]sqlcgen.Label, error) {
	unique := dedupNonEmpty(taskIDs)
	out := make(map[string][]sqlcgen.Label, len(unique))
	if len(unique) == 0 {
		return out, nil
	}

	inClause, args := makeInPlaceholders(unique)
	query := fmt.Sprintf(`SELECT tl.task_id, l.id, l.name, l.color, l.created_at
FROM task_labels tl
JOIN labels l ON l.id = tl.label_id
WHERE tl.task_id IN (%s)
ORDER BY l.name ASC`, inClause)

	rows, err := s.ReadDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: batch list labels: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var taskID string
		var lbl sqlcgen.Label
		if err := rows.Scan(&taskID, &lbl.ID, &lbl.Name, &lbl.Color, &lbl.CreatedAt); err != nil {
			return nil, fmt.Errorf("store: scan task label: %w", err)
		}
		out[taskID] = append(out[taskID], lbl)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate task labels: %w", err)
	}
	return out, nil
}

// ListExternalRefsByTaskIDs batch-loads external_refs for the given task IDs.
func (s *Store) ListExternalRefsByTaskIDs(ctx context.Context, taskIDs []string) (map[string][]sqlcgen.ExternalRef, error) {
	unique := dedupNonEmpty(taskIDs)
	out := make(map[string][]sqlcgen.ExternalRef, len(unique))
	if len(unique) == 0 {
		return out, nil
	}

	inClause, args := makeInPlaceholders(unique)
	query := fmt.Sprintf(`SELECT entity_type, entity_id, provider, external_id, external_url, metadata, created_at, updated_at
FROM external_refs
WHERE entity_type = 'task' AND entity_id IN (%s)
ORDER BY provider ASC, external_id ASC`, inClause)

	rows, err := s.ReadDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: batch list external refs: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var ref sqlcgen.ExternalRef
		if err := rows.Scan(
			&ref.EntityType,
			&ref.EntityID,
			&ref.Provider,
			&ref.ExternalID,
			&ref.ExternalUrl,
			&ref.Metadata,
			&ref.CreatedAt,
			&ref.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("store: scan external ref: %w", err)
		}
		out[ref.EntityID] = append(out[ref.EntityID], ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate external refs: %w", err)
	}
	return out, nil
}

// ListSubtasksByParentIDs batch-loads non-deleted subtasks for the given parent task IDs.
func (s *Store) ListSubtasksByParentIDs(ctx context.Context, parentIDs []string) (map[string][]TaskRow, error) {
	unique := dedupNonEmpty(parentIDs)
	out := make(map[string][]TaskRow, len(unique))
	if len(unique) == 0 {
		return out, nil
	}

	inClause, args := makeInPlaceholders(unique)
	query := fmt.Sprintf(`SELECT
		t.id, t.number, t.project_id, t.parent_task_id, t.title, t.description, t.status, t.priority,
		t.assignee_id, t.due_at, t.start_at, t.position, t.version,
		t.created_by, t.updated_by, t.created_at, t.updated_at, t.completed_at, t.deleted_at,
		`+blockedSubquery+` AS is_blocked
	FROM tasks t
	WHERE t.parent_task_id IN (%s) AND t.deleted_at IS NULL
	ORDER BY t.position ASC, t.number ASC`, inClause)

	rows, err := s.ReadDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: batch list subtasks: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var row TaskRow
		if err := rows.Scan(
			&row.ID,
			&row.Number,
			&row.ProjectID,
			&row.ParentTaskID,
			&row.Title,
			&row.Description,
			&row.Status,
			&row.Priority,
			&row.AssigneeID,
			&row.DueAt,
			&row.StartAt,
			&row.Position,
			&row.Version,
			&row.CreatedBy,
			&row.UpdatedBy,
			&row.CreatedAt,
			&row.UpdatedAt,
			&row.CompletedAt,
			&row.DeletedAt,
			&row.IsBlocked,
		); err != nil {
			return nil, fmt.Errorf("store: scan subtask: %w", err)
		}
		if row.ParentTaskID != nil {
			out[*row.ParentTaskID] = append(out[*row.ParentTaskID], row)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate subtasks: %w", err)
	}
	return out, nil
}

// ListDependenciesByTaskIDs batch-loads dependencies and dependents for the given task IDs.
func (s *Store) ListDependenciesByTaskIDs(ctx context.Context, taskIDs []string) (map[string][]TaskRow, map[string][]TaskRow, error) {
	unique := dedupNonEmpty(taskIDs)
	deps := make(map[string][]TaskRow, len(unique))
	dependents := make(map[string][]TaskRow, len(unique))
	if len(unique) == 0 {
		return deps, dependents, nil
	}

	inClause, args := makeInPlaceholders(unique)

	depsQuery := fmt.Sprintf(`SELECT
		td.task_id,
		t.id, t.number, t.project_id, t.parent_task_id, t.title, t.description, t.status, t.priority,
		t.assignee_id, t.due_at, t.start_at, t.position, t.version,
		t.created_by, t.updated_by, t.created_at, t.updated_at, t.completed_at, t.deleted_at,
		`+blockedSubquery+` AS is_blocked
	FROM task_dependencies td
	JOIN tasks t ON t.id = td.depends_on_task_id
	WHERE td.task_id IN (%s) AND t.deleted_at IS NULL
	ORDER BY t.number ASC`, inClause)

	if err := s.scanGroupedTaskRows(ctx, depsQuery, args, deps); err != nil {
		return nil, nil, fmt.Errorf("store: batch list dependencies: %w", err)
	}

	dependentsQuery := fmt.Sprintf(`SELECT
		td.depends_on_task_id,
		t.id, t.number, t.project_id, t.parent_task_id, t.title, t.description, t.status, t.priority,
		t.assignee_id, t.due_at, t.start_at, t.position, t.version,
		t.created_by, t.updated_by, t.created_at, t.updated_at, t.completed_at, t.deleted_at,
		`+blockedSubquery+` AS is_blocked
	FROM task_dependencies td
	JOIN tasks t ON t.id = td.task_id
	WHERE td.depends_on_task_id IN (%s) AND t.deleted_at IS NULL
	ORDER BY t.number ASC`, inClause)

	if err := s.scanGroupedTaskRows(ctx, dependentsQuery, args, dependents); err != nil {
		return nil, nil, fmt.Errorf("store: batch list dependents: %w", err)
	}

	return deps, dependents, nil
}

func (s *Store) scanGroupedTaskRows(ctx context.Context, query string, args []any, dst map[string][]TaskRow) error {
	rows, err := s.ReadDB.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var ownerID string
		var row TaskRow
		if err := rows.Scan(
			&ownerID,
			&row.ID,
			&row.Number,
			&row.ProjectID,
			&row.ParentTaskID,
			&row.Title,
			&row.Description,
			&row.Status,
			&row.Priority,
			&row.AssigneeID,
			&row.DueAt,
			&row.StartAt,
			&row.Position,
			&row.Version,
			&row.CreatedBy,
			&row.UpdatedBy,
			&row.CreatedAt,
			&row.UpdatedAt,
			&row.CompletedAt,
			&row.DeletedAt,
			&row.IsBlocked,
		); err != nil {
			return err
		}
		dst[ownerID] = append(dst[ownerID], row)
	}
	return rows.Err()
}
