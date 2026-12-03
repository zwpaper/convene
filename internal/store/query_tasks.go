package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

const (
	defaultTaskQueryLimit = 50
	maxTaskQueryLimit     = 200
)

// ErrInvalidQuery indicates a caller-supplied task query is malformed.
var ErrInvalidQuery = errors.New("invalid query")

var taskRefQueryRe = regexp.MustCompile(`(?i)^(?:TASK-|#)(\d+)$`)

const blockedSubquery = `EXISTS (
	SELECT 1
	FROM task_dependencies td
	JOIN tasks dep ON dep.id = td.depends_on_task_id
	WHERE td.task_id = t.id
	  AND dep.deleted_at IS NULL
	  AND dep.status NOT IN ('done', 'cancelled')
)`

// TaskQuery defines dynamic filter, search, sort, and keyset pagination parameters.
type TaskQuery struct {
	ProjectID       string   `json:"project_id,omitempty"`
	ParentTaskID    string   `json:"parent_task_id,omitempty"`
	TopLevelOnly    bool     `json:"top_level_only,omitempty"`
	Statuses        []string `json:"statuses,omitempty"`
	IncludeClosed   bool     `json:"include_closed,omitempty"`
	IncludeDeferred bool     `json:"include_deferred,omitempty"`
	IncludeDeleted  bool     `json:"include_deleted,omitempty"`
	Priorities      []int64  `json:"priorities,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	TagMode         string   `json:"tag_mode,omitempty"` // "all" | "any"
	AssigneeID      string   `json:"assignee_id,omitempty"`
	Unassigned      bool     `json:"unassigned,omitempty"`
	Due             string   `json:"due,omitempty"` // "overdue" | "today" | "week" | "month"
	DueBefore       *int64   `json:"due_before,omitempty"`
	DueAfter        *int64   `json:"due_after,omitempty"`
	StartBefore     *int64   `json:"start_before,omitempty"`
	StartAfter      *int64   `json:"start_after,omitempty"`
	TZ              string   `json:"tz,omitempty"`
	Blocked         *bool    `json:"blocked,omitempty"`
	Deferred        *bool    `json:"deferred,omitempty"`
	Ready           *bool    `json:"ready,omitempty"`
	Query           string   `json:"query,omitempty"`
	Sort            string   `json:"sort,omitempty"`  // created_at|updated_at|due_at|start_at|priority|position|number[:asc|desc]
	Order           string   `json:"order,omitempty"` // asc|desc
	Limit           int      `json:"limit,omitempty"`
	Cursor          string   `json:"cursor,omitempty"`
	Now             *int64   `json:"-"`
}

// TaskRow represents a task row with derived dependency blocking status.
type TaskRow struct {
	sqlcgen.Task
	IsBlocked bool `json:"is_blocked"`
}

// TaskQueryResult contains paginated task results.
type TaskQueryResult struct {
	Tasks      []TaskRow `json:"tasks"`
	NextCursor string    `json:"next_cursor,omitempty"`
	HasMore    bool      `json:"has_more"`
}

type taskCursor struct {
	Sort     string   `json:"sort"`
	Dir      string   `json:"dir"`
	ID       string   `json:"id"`
	IntVal   *int64   `json:"int_val,omitempty"`
	FloatVal *float64 `json:"float_val,omitempty"`
	IsNull   bool     `json:"is_null,omitempty"`
}

// BuildFTS5Query sanitizes and tokenizes a user search string into safe FTS5
// double-quoted prefix tokens so arbitrary punctuation or boolean keywords never
// trigger FTS5 syntax or column-filter errors.
func BuildFTS5Query(raw string) string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	tokens := make([]string, 0, len(fields))
	for _, f := range fields {
		cleaned := strings.ReplaceAll(f, `"`, "")
		cleaned = strings.TrimSpace(cleaned)
		if cleaned == "" {
			continue
		}
		tokens = append(tokens, `"`+cleaned+`"*`)
	}
	return strings.Join(tokens, " ")
}

// QueryTasks executes a dynamic task search/filter query with keyset pagination against ReadDB.
func (s *Store) QueryTasks(ctx context.Context, q TaskQuery) (TaskQueryResult, error) {
	if q.Unassigned && q.AssigneeID != "" {
		return TaskQueryResult{}, fmt.Errorf("%w: unassigned and assignee_id cannot both be set", ErrInvalidQuery)
	}
	if q.TopLevelOnly && q.ParentTaskID != "" {
		return TaskQueryResult{}, fmt.Errorf("%w: top_level_only and parent_task_id cannot both be set", ErrInvalidQuery)
	}

	tzName := strings.TrimSpace(q.TZ)
	if tzName == "" {
		tzName = "UTC"
	}
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		return TaskQueryResult{}, fmt.Errorf("%w: invalid timezone %q", ErrInvalidQuery, q.TZ)
	}

	sortCol, sortDir, err := parseSort(q.Sort, q.Order)
	if err != nil {
		return TaskQueryResult{}, err
	}

	if q.Limit < 0 {
		return TaskQueryResult{}, fmt.Errorf("%w: limit must be non-negative", ErrInvalidQuery)
	}
	limit := q.Limit
	if limit == 0 {
		limit = defaultTaskQueryLimit
	} else if limit > maxTaskQueryLimit {
		limit = maxTaskQueryLimit
	}

	nowMs := time.Now().UnixMilli()
	if q.Now != nil {
		nowMs = *q.Now
	}

	var (
		joins []string
		where []string
		args  []any
	)

	if !q.IncludeDeleted {
		where = append(where, "t.deleted_at IS NULL")
	}

	if q.ProjectID != "" {
		where = append(where, "t.project_id = ?")
		args = append(args, q.ProjectID)
	}

	if q.TopLevelOnly {
		where = append(where, "t.parent_task_id IS NULL")
	} else if q.ParentTaskID != "" {
		where = append(where, "t.parent_task_id = ?")
		args = append(args, q.ParentTaskID)
	}

	if len(q.Statuses) > 0 {
		placeholders := make([]string, len(q.Statuses))
		for i, st := range q.Statuses {
			switch st {
			case "backlog", "todo", "in_progress", "done", "cancelled":
			default:
				return TaskQueryResult{}, fmt.Errorf("%w: invalid status %q", ErrInvalidQuery, st)
			}
			placeholders[i] = "?"
			args = append(args, st)
		}
		where = append(where, fmt.Sprintf("t.status IN (%s)", strings.Join(placeholders, ",")))
	} else if !q.IncludeClosed {
		where = append(where, "t.status NOT IN ('done', 'cancelled')")
	}

	if len(q.Priorities) > 0 {
		placeholders := make([]string, len(q.Priorities))
		for i, p := range q.Priorities {
			if p < 0 || p > 4 {
				return TaskQueryResult{}, fmt.Errorf("%w: priority %d must be between 0 and 4", ErrInvalidQuery, p)
			}
			placeholders[i] = "?"
			args = append(args, p)
		}
		where = append(where, fmt.Sprintf("t.priority IN (%s)", strings.Join(placeholders, ",")))
	}

	if len(q.Tags) > 0 {
		switch q.TagMode {
		case "", "any":
			placeholders := make([]string, len(q.Tags))
			for i, tag := range q.Tags {
				placeholders[i] = "?"
				args = append(args, tag)
			}
			where = append(where, fmt.Sprintf(`EXISTS (
				SELECT 1
				FROM task_labels tl
				JOIN labels l ON l.id = tl.label_id
				WHERE tl.task_id = t.id AND l.name IN (%s)
			)`, strings.Join(placeholders, ",")))
		case "all":
			for _, tag := range q.Tags {
				where = append(where, `EXISTS (
					SELECT 1
					FROM task_labels tl
					JOIN labels l ON l.id = tl.label_id
					WHERE tl.task_id = t.id AND l.name = ?
				)`)
				args = append(args, tag)
			}
		default:
			return TaskQueryResult{}, fmt.Errorf("%w: invalid tag_mode %q", ErrInvalidQuery, q.TagMode)
		}
	}

	if q.Unassigned {
		where = append(where, "t.assignee_id IS NULL")
	} else if q.AssigneeID != "" {
		where = append(where, "t.assignee_id = ?")
		args = append(args, q.AssigneeID)
	}

	if q.Due != "" {
		now := time.UnixMilli(nowMs).In(loc)
		dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)

		switch q.Due {
		case "overdue":
			where = append(where, "t.due_at IS NOT NULL AND t.due_at < ? AND t.status NOT IN ('done', 'cancelled')")
			args = append(args, nowMs)
		case "today":
			where = append(where, "t.due_at IS NOT NULL AND t.due_at >= ? AND t.due_at < ?")
			args = append(args, dayStart.UnixMilli(), dayStart.AddDate(0, 0, 1).UnixMilli())
		case "week":
			where = append(where, "t.due_at IS NOT NULL AND t.due_at >= ? AND t.due_at < ?")
			args = append(args, dayStart.UnixMilli(), dayStart.AddDate(0, 0, 7).UnixMilli())
		case "month":
			where = append(where, "t.due_at IS NOT NULL AND t.due_at >= ? AND t.due_at < ?")
			args = append(args, dayStart.UnixMilli(), dayStart.AddDate(0, 1, 0).UnixMilli())
		default:
			return TaskQueryResult{}, fmt.Errorf("%w: invalid due filter %q", ErrInvalidQuery, q.Due)
		}
	}

	if q.DueBefore != nil {
		where = append(where, "t.due_at IS NOT NULL AND t.due_at < ?")
		args = append(args, *q.DueBefore)
	}

	if q.DueAfter != nil {
		where = append(where, "t.due_at IS NOT NULL AND t.due_at > ?")
		args = append(args, *q.DueAfter)
	}

	if q.StartBefore != nil {
		where = append(where, "t.start_at IS NOT NULL AND t.start_at < ?")
		args = append(args, *q.StartBefore)
	}

	if q.StartAfter != nil {
		where = append(where, "t.start_at IS NOT NULL AND t.start_at > ?")
		args = append(args, *q.StartAfter)
	}

	if q.Blocked != nil {
		if *q.Blocked {
			where = append(where, blockedSubquery)
		} else {
			where = append(where, "NOT "+blockedSubquery)
		}
	}

	if q.Deferred != nil {
		if *q.Deferred {
			where = append(where, "t.start_at IS NOT NULL AND t.start_at > ?")
			args = append(args, nowMs)
		} else {
			where = append(where, "(t.start_at IS NULL OR t.start_at <= ?)")
			args = append(args, nowMs)
		}
	} else if !q.IncludeDeferred {
		where = append(where, "(t.start_at IS NULL OR t.start_at <= ?)")
		args = append(args, nowMs)
	}

	if q.Ready != nil {
		if *q.Ready {
			where = append(where, "(t.status NOT IN ('done', 'cancelled') AND (t.start_at IS NULL OR t.start_at <= ?) AND NOT "+blockedSubquery+")")
			args = append(args, nowMs)
		} else {
			where = append(where, "NOT (t.status NOT IN ('done', 'cancelled') AND (t.start_at IS NULL OR t.start_at <= ?) AND NOT "+blockedSubquery+")")
			args = append(args, nowMs)
		}
	}

	trimmedQuery := strings.TrimSpace(q.Query)
	ftsQuery := BuildFTS5Query(trimmedQuery)
	if ftsQuery != "" {
		if m := taskRefQueryRe.FindStringSubmatch(trimmedQuery); len(m) == 2 {
			if num, parseErr := strconv.ParseInt(m[1], 10, 64); parseErr == nil && num > 0 {
				where = append(where, "(t.number = ? OR t.rowid IN (SELECT rowid FROM tasks_fts WHERE tasks_fts MATCH ?))")
				args = append(args, num, ftsQuery)
			} else {
				joins = append(joins, "JOIN tasks_fts ON tasks_fts.rowid = t.rowid")
				where = append(where, "tasks_fts MATCH ?")
				args = append(args, ftsQuery)
			}
		} else {
			joins = append(joins, "JOIN tasks_fts ON tasks_fts.rowid = t.rowid")
			where = append(where, "tasks_fts MATCH ?")
			args = append(args, ftsQuery)
		}
	}

	if q.Cursor != "" {
		cur, err := decodeTaskCursor(q.Cursor)
		if err != nil {
			return TaskQueryResult{}, err
		}
		if cur.Sort != sortCol || cur.Dir != sortDir {
			return TaskQueryResult{}, fmt.Errorf("%w: cursor does not match sort order", ErrInvalidQuery)
		}
		cond, cArgs, err := buildCursorPredicate(sortCol, sortDir, cur)
		if err != nil {
			return TaskQueryResult{}, err
		}
		where = append(where, cond)
		args = append(args, cArgs...)
	}

	var sqlBuilder strings.Builder
	sqlBuilder.WriteString(`SELECT
		t.id, t.number, t.project_id, t.parent_task_id, t.title, t.description, t.status, t.priority,
		t.assignee_id, t.due_at, t.start_at, t.position, t.version,
		t.created_by, t.updated_by, t.created_at, t.updated_at, t.completed_at, t.deleted_at,
		` + blockedSubquery + ` AS is_blocked
	FROM tasks t`)
	for _, j := range joins {
		sqlBuilder.WriteString("\n" + j)
	}
	if len(where) > 0 {
		sqlBuilder.WriteString("\nWHERE " + strings.Join(where, "\n  AND "))
	}
	sqlBuilder.WriteString(fmt.Sprintf("\nORDER BY t.%s %s, t.id %s", sortCol, sortDir, sortDir))
	sqlBuilder.WriteString("\nLIMIT ?")
	args = append(args, limit+1)

	rows, err := s.ReadDB.QueryContext(ctx, sqlBuilder.String(), args...)
	if err != nil {
		if ftsQuery != "" && strings.Contains(strings.ToLower(err.Error()), "fts5") {
			return TaskQueryResult{}, fmt.Errorf("%w: invalid search query: %v", ErrInvalidQuery, err)
		}
		return TaskQueryResult{}, fmt.Errorf("store: query tasks: %w", err)
	}
	defer rows.Close()

	items := []TaskRow{}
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
			return TaskQueryResult{}, fmt.Errorf("store: scan task row: %w", err)
		}
		items = append(items, row)
	}
	if err := rows.Err(); err != nil {
		return TaskQueryResult{}, fmt.Errorf("store: iterate task rows: %w", err)
	}

	hasMore := false
	var nextCursor string
	if len(items) > limit {
		hasMore = true
		items = items[:limit]
		last := items[len(items)-1]
		nextCursor, err = encodeTaskCursor(sortCol, sortDir, last.Task)
		if err != nil {
			return TaskQueryResult{}, err
		}
	}

	return TaskQueryResult{
		Tasks:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

func parseSort(sortExpr, orderExpr string) (col string, dir string, err error) {
	col = "created_at"
	dir = "DESC"

	s := strings.TrimSpace(strings.ToLower(sortExpr))
	o := strings.TrimSpace(strings.ToLower(orderExpr))

	if s != "" {
		switch {
		case strings.Contains(s, ":"):
			parts := strings.SplitN(s, ":", 2)
			col = strings.TrimSpace(parts[0])
			if d := strings.TrimSpace(parts[1]); d != "" {
				o = d
			}
		case strings.Contains(s, " "):
			parts := strings.Fields(s)
			if len(parts) > 2 {
				return "", "", fmt.Errorf("%w: invalid sort %q", ErrInvalidQuery, sortExpr)
			}
			col = parts[0]
			if len(parts) == 2 {
				o = parts[1]
			}
		default:
			col = s
		}
	}

	switch col {
	case "created_at", "updated_at", "due_at", "start_at", "priority", "position", "number":
	default:
		return "", "", fmt.Errorf("%w: unsupported sort column %q", ErrInvalidQuery, col)
	}

	if o != "" {
		switch o {
		case "asc":
			dir = "ASC"
		case "desc":
			dir = "DESC"
		default:
			return "", "", fmt.Errorf("%w: unsupported sort direction %q", ErrInvalidQuery, o)
		}
	} else if s != "" {
		// Default direction when sort field is specified without explicit direction:
		// position/number/due_at/start_at default ASC; created_at/updated_at/priority default DESC.
		switch col {
		case "position", "number", "due_at", "start_at":
			dir = "ASC"
		default:
			dir = "DESC"
		}
	}

	return col, dir, nil
}

func encodeTaskCursor(sortCol, sortDir string, t sqlcgen.Task) (string, error) {
	c := taskCursor{
		Sort: sortCol,
		Dir:  sortDir,
		ID:   t.ID,
	}

	switch sortCol {
	case "created_at":
		v := t.CreatedAt
		c.IntVal = &v
	case "updated_at":
		v := t.UpdatedAt
		c.IntVal = &v
	case "priority":
		v := t.Priority
		c.IntVal = &v
	case "number":
		v := t.Number
		c.IntVal = &v
	case "position":
		v := t.Position
		c.FloatVal = &v
	case "due_at":
		if t.DueAt == nil {
			c.IsNull = true
		} else {
			v := *t.DueAt
			c.IntVal = &v
		}
	case "start_at":
		if t.StartAt == nil {
			c.IsNull = true
		} else {
			v := *t.StartAt
			c.IntVal = &v
		}
	default:
		return "", fmt.Errorf("store: unsupported cursor sort column %q", sortCol)
	}

	raw, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("store: encode cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func decodeTaskCursor(encoded string) (taskCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return taskCursor{}, fmt.Errorf("%w: invalid cursor encoding: %w", ErrInvalidQuery, err)
	}
	var c taskCursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return taskCursor{}, fmt.Errorf("%w: invalid cursor payload: %w", ErrInvalidQuery, err)
	}
	if c.ID == "" || c.Sort == "" || (c.Dir != "ASC" && c.Dir != "DESC") {
		return taskCursor{}, fmt.Errorf("%w: malformed cursor", ErrInvalidQuery)
	}
	return c, nil
}

func buildCursorPredicate(sortCol, sortDir string, c taskCursor) (string, []any, error) {
	op := ">"
	if sortDir == "DESC" {
		op = "<"
	}

	if sortCol == "due_at" || sortCol == "start_at" {
		if c.IsNull {
			if sortDir == "ASC" {
				// SQLite ASC puts NULLs first. Remaining rows are non-null OR (null with id > c.ID).
				return fmt.Sprintf("(t.%s IS NOT NULL OR (t.%s IS NULL AND t.id > ?))", sortCol, sortCol), []any{c.ID}, nil
			}
			// SQLite DESC puts NULLs last. Remaining rows are null with id < c.ID.
			return fmt.Sprintf("(t.%s IS NULL AND t.id < ?)", sortCol), []any{c.ID}, nil
		}
		if c.IntVal == nil {
			return "", nil, fmt.Errorf("%w: cursor missing %s value", ErrInvalidQuery, sortCol)
		}
		if sortDir == "ASC" {
			return fmt.Sprintf("(t.%s > ? OR (t.%s = ? AND t.id > ?))", sortCol, sortCol), []any{*c.IntVal, *c.IntVal, c.ID}, nil
		}
		return fmt.Sprintf("(t.%s IS NULL OR t.%s < ? OR (t.%s = ? AND t.id < ?))", sortCol, sortCol, sortCol), []any{*c.IntVal, *c.IntVal, c.ID}, nil
	}

	var val any
	switch sortCol {
	case "position":
		if c.FloatVal == nil {
			return "", nil, fmt.Errorf("%w: cursor missing position value", ErrInvalidQuery)
		}
		val = *c.FloatVal
	case "created_at", "updated_at", "priority", "number":
		if c.IntVal == nil {
			return "", nil, fmt.Errorf("%w: cursor missing %s value", ErrInvalidQuery, sortCol)
		}
		val = *c.IntVal
	default:
		return "", nil, fmt.Errorf("store: unsupported cursor sort column %q", sortCol)
	}

	pred := fmt.Sprintf("(t.%s %s ? OR (t.%s = ? AND t.id %s ?))", sortCol, op, sortCol, op)
	return pred, []any{val, val, c.ID}, nil
}
