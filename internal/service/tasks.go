package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/store"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

const (
	minPositionSpacing     = 0.01
	defaultWaitTimeout     = 30 * time.Second
	maxWaitTimeout         = 60 * time.Second
	maxConcurrentWaiters   = 512
	defaultEventQueryLimit = 50
	maxEventQueryLimit     = 200
)

var validTaskStatuses = map[string]bool{
	"backlog":     true,
	"todo":        true,
	"in_progress": true,
	"done":        true,
	"cancelled":   true,
}

var validEventCategories = map[string]bool{
	"comment":  true,
	"activity": true,
	"system":   true,
}

// PatchField distinguishes omitted JSON fields from explicit null or non-null values.
type PatchField[T any] struct {
	Set   bool
	Value *T
}

func (p *PatchField[T]) UnmarshalJSON(data []byte) error {
	p.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		p.Value = nil
		return nil
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	p.Value = &v
	return nil
}

// CreateTaskInput defines fields for creating a task.
type CreateTaskInput struct {
	ProjectID    string   `json:"project_id"`
	ParentTaskID *string  `json:"parent_task_id,omitempty"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Status       string   `json:"status"`
	Priority     *int64   `json:"priority"`
	AssigneeID   *string  `json:"assignee_id"`
	DueAt        *int64   `json:"due_at"`
	StartAt      *int64   `json:"start_at"`
	Position     *float64 `json:"position"`
	Labels       []string `json:"labels,omitempty"`
}

// IdempotencyInput carries idempotency metadata for idempotent endpoints.
type IdempotencyInput struct {
	Key         string
	Method      string
	Path        string
	RequestHash string
}

// IdempotencyReplay holds a previously recorded response.
type IdempotencyReplay struct {
	Status int
	Body   []byte
}

// CreateTaskResult holds the created task or replayed idempotency payload.
type CreateTaskResult struct {
	Task     TaskView
	Replayed *IdempotencyReplay
}

// TaskQueryInput extends store.TaskQuery with caller-relative filters and includes.
type TaskQueryInput struct {
	store.TaskQuery
	AssigneeMe bool     `json:"assignee_me,omitempty"`
	Include    []string `json:"include,omitempty"`
}

// TaskQueryResult contains enriched TaskViews and pagination metadata.
type TaskQueryResult struct {
	Tasks      []TaskView `json:"tasks"`
	NextCursor string     `json:"next_cursor,omitempty"`
	HasMore    bool       `json:"has_more"`
}

// PatchTaskInput defines mutable task fields for PATCH.
type PatchTaskInput struct {
	ParentTaskID PatchField[string] `json:"parent_task_id"`
	Title        *string            `json:"title"`
	Description  *string            `json:"description"`
	Status       *string            `json:"status"`
	Priority     *int64             `json:"priority"`
	AssigneeID   PatchField[string] `json:"assignee_id"`
	DueAt        PatchField[int64]  `json:"due_at"`
	StartAt      PatchField[int64]  `json:"start_at"`
	Position     *float64           `json:"position"`
}

// MoveTaskInput defines positioning parameters for MoveTask.
type MoveTaskInput struct {
	Status   *string  `json:"status"`
	Before   *string  `json:"before"`
	After    *string  `json:"after"`
	Position *float64 `json:"position"`
}

// WaitResult is returned by WaitForTaskEvents.
type WaitResult struct {
	Reason string      `json:"reason"`
	Events []EventView `json:"events"`
}

// DependenciesView contains dependencies and dependents for a task.
type DependenciesView struct {
	Dependencies []TaskView `json:"dependencies"`
	Dependents   []TaskView `json:"dependents"`
}

// AddTaskLabelsResult holds the updated task labels or replayed idempotency payload.
type AddTaskLabelsResult struct {
	Labels   []sqlcgen.Label
	Replayed *IdempotencyReplay
}

// AddDependencyResult holds the updated dependencies view or replayed idempotency payload.
type AddDependencyResult struct {
	Dependencies DependenciesView
	Replayed     *IdempotencyReplay
}

// AddCommentResult holds the created comment event or replayed idempotency payload.
type AddCommentResult struct {
	Event    EventView
	Replayed *IdempotencyReplay
}

func parseIncludeSet(includes []string) (map[string]bool, error) {
	includeSet := make(map[string]bool, len(includes))
	for _, raw := range includes {
		for _, part := range strings.Split(raw, ",") {
			inc := strings.TrimSpace(part)
			if inc == "" {
				continue
			}
			switch inc {
			case "labels", "dependencies", "external_refs", "subtasks":
				includeSet[inc] = true
			default:
				return nil, validationErr(fmt.Sprintf("unsupported include %q", inc))
			}
		}
	}
	return includeSet, nil
}

// CreateTask creates a new task, emits task.created, and optionally records idempotency.
func (s *Service) CreateTask(ctx context.Context, caller identity.Caller, input CreateTaskInput, idem *IdempotencyInput) (CreateTaskResult, error) {
	if idem != nil && idem.Key != "" {
		existing, err := s.store.ReadQueries().GetIdempotencyKey(ctx, sqlcgen.GetIdempotencyKeyParams{
			ActorID: caller.Actor.ID,
			Key:     idem.Key,
		})
		if err == nil {
			if existing.RequestHash != idem.RequestHash || existing.Method != idem.Method || existing.Path != idem.Path {
				return CreateTaskResult{}, ErrIdempotencyMismatch
			}
			return CreateTaskResult{
				Replayed: &IdempotencyReplay{
					Status: int(existing.ResponseStatus),
					Body:   []byte(existing.ResponseBody),
				},
			}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return CreateTaskResult{}, err
		}
	}

	title := strings.TrimSpace(input.Title)
	if title == "" {
		return CreateTaskResult{}, validationErr("task title is required")
	}
	if strings.TrimSpace(input.ProjectID) == "" {
		return CreateTaskResult{}, validationErr("project_id is required")
	}

	status := strings.TrimSpace(input.Status)
	if status == "" {
		status = "todo"
	}
	if !validTaskStatuses[status] {
		return CreateTaskResult{}, validationErr(fmt.Sprintf("invalid status %q", status))
	}

	var priority int64
	if input.Priority != nil {
		priority = *input.Priority
	}
	if priority < 0 || priority > 4 {
		return CreateTaskResult{}, validationErr("priority must be between 0 and 4")
	}

	if input.StartAt != nil && input.DueAt != nil && *input.StartAt > *input.DueAt {
		return CreateTaskResult{}, validationErr("start_at must be less than or equal to due_at")
	}

	var assigneePtr *string
	if input.AssigneeID != nil && strings.TrimSpace(*input.AssigneeID) != "" {
		aid := strings.TrimSpace(*input.AssigneeID)
		assigneePtr = &aid
	}

	var labelNames []string
	for _, raw := range input.Labels {
		name := strings.TrimSpace(raw)
		if name == "" {
			return CreateTaskResult{}, validationErr("label name must not be empty")
		}
		labelNames = append(labelNames, name)
	}

	taskID, err := store.NewUUIDv7()
	if err != nil {
		return CreateTaskResult{}, err
	}
	now := time.Now().UnixMilli()

	var (
		createdView TaskView
		replayed    *IdempotencyReplay
	)
	err = s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		if idem != nil && idem.Key != "" {
			existing, err := q.GetIdempotencyKey(ctx, sqlcgen.GetIdempotencyKeyParams{
				ActorID: caller.Actor.ID,
				Key:     idem.Key,
			})
			if err == nil {
				if existing.RequestHash != idem.RequestHash || existing.Method != idem.Method || existing.Path != idem.Path {
					return ErrIdempotencyMismatch
				}
				replayed = &IdempotencyReplay{
					Status: int(existing.ResponseStatus),
					Body:   []byte(existing.ResponseBody),
				}
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}

		proj, err := resolveProject(ctx, q, input.ProjectID)
		if err != nil {
			return err
		}

		var parentTaskID *string
		var parentReadableID *string
		if input.ParentTaskID != nil && strings.TrimSpace(*input.ParentTaskID) != "" {
			parent, err := s.resolveTask(ctx, q, *input.ParentTaskID)
			if err != nil {
				return err
			}
			parentTaskID = &parent.ID
			pr := fmt.Sprintf("TASK-%d", parent.Number)
			parentReadableID = &pr
		}

		if assigneePtr != nil {
			if _, err := q.GetActorByID(ctx, *assigneePtr); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return validationErr(fmt.Sprintf("assignee actor %q not found", *assigneePtr))
				}
				return err
			}
		}

		num, err := q.NextTaskNumber(ctx)
		if err != nil {
			return err
		}

		var pos float64
		if input.Position != nil {
			pos = *input.Position
		} else {
			maxPos, err := q.GetMaxTaskPosition(ctx, sqlcgen.GetMaxTaskPositionParams{
				ProjectID: proj.ID,
				Status:    status,
			})
			if err != nil {
				return err
			}
			pos = maxPos + 1.0
		}

		var completedAt *int64
		if status == "done" {
			completedAt = &now
		}

		task, err := q.CreateTask(ctx, sqlcgen.CreateTaskParams{
			ID:           taskID,
			Number:       num,
			ProjectID:    proj.ID,
			ParentTaskID: parentTaskID,
			Title:        title,
			Description:  input.Description,
			Status:       status,
			Priority:     priority,
			AssigneeID:   assigneePtr,
			DueAt:        input.DueAt,
			StartAt:      input.StartAt,
			Position:     pos,
			CreatedBy:    caller.Actor.ID,
			UpdatedBy:    caller.Actor.ID,
			CreatedAt:    now,
			UpdatedAt:    now,
			CompletedAt:  completedAt,
		})
		if err != nil {
			return err
		}

		var attachedLabels []sqlcgen.Label
		for _, lname := range labelNames {
			lid, idErr := store.NewUUIDv7()
			if idErr != nil {
				return idErr
			}
			lbl, lErr := q.UpsertLabel(ctx, sqlcgen.UpsertLabelParams{
				ID:        lid,
				Name:      lname,
				CreatedAt: now,
			})
			if lErr != nil {
				return lErr
			}
			if _, aErr := q.AttachTaskLabel(ctx, sqlcgen.AttachTaskLabelParams{
				TaskID:  task.ID,
				LabelID: lbl.ID,
			}); aErr != nil {
				return aErr
			}
			attachedLabels = append(attachedLabels, lbl)
		}

		evPayload := map[string]any{
			"number":     task.Number,
			"title":      task.Title,
			"status":     task.Status,
			"priority":   task.Priority,
			"project_id": task.ProjectID,
		}
		if task.ParentTaskID != nil {
			evPayload["parent_task_id"] = *task.ParentTaskID
		}
		createdEv, err := appendTaskEventRet(ctx, q, task.ID, caller.Actor.ID, "task.created", "activity", evPayload, now)
		if err != nil {
			return err
		}

		createdView = taskToView(task, false)
		createdView.ParentReadableID = parentReadableID
		createdView.LastEventID = createdEv.ID
		if len(attachedLabels) > 0 {
			createdView.Labels = attachedLabels
		}
		views := []TaskView{createdView}
		if err := enrichTaskViewsActors(ctx, q, views); err != nil {
			return err
		}
		createdView = views[0]

		if idem != nil && idem.Key != "" {
			bodyBytes, mErr := json.Marshal(createdView)
			if mErr != nil {
				return mErr
			}
			if _, iErr := q.InsertIdempotencyKey(ctx, sqlcgen.InsertIdempotencyKeyParams{
				ActorID:        caller.Actor.ID,
				Key:            idem.Key,
				Method:         idem.Method,
				Path:           idem.Path,
				RequestHash:    idem.RequestHash,
				ResponseStatus: http.StatusCreated,
				ResponseBody:   string(bodyBytes),
				CreatedAt:      now,
			}); iErr != nil {
				return iErr
			}
		}

		return nil
	})
	if err != nil {
		return CreateTaskResult{}, err
	}

	if replayed != nil {
		return CreateTaskResult{Replayed: replayed}, nil
	}

	s.broker.Notify(createdView.ID)
	return CreateTaskResult{Task: createdView}, nil
}

// GetTask fetches a single task by dual reference with optional includes.
func (s *Service) GetTask(ctx context.Context, ref string, includes ...string) (TaskView, error) {
	includeSet, err := parseIncludeSet(includes)
	if err != nil {
		return TaskView{}, err
	}

	rq := s.store.ReadQueries()
	task, err := s.resolveTask(ctx, rq, ref)
	if err != nil {
		return TaskView{}, err
	}

	view := taskToView(task, false)

	nestedIDs := []string{task.ID}

	if includeSet["labels"] {
		labels, err := rq.ListTaskLabels(ctx, task.ID)
		if err != nil {
			return TaskView{}, err
		}
		if labels == nil {
			labels = []sqlcgen.Label{}
		}
		view.Labels = labels
	}

	if includeSet["dependencies"] {
		deps, err := rq.ListTaskDependencies(ctx, task.ID)
		if err != nil {
			return TaskView{}, err
		}
		depViews := make([]TaskView, 0, len(deps))
		for _, dep := range deps {
			depViews = append(depViews, taskToView(dep, false))
			nestedIDs = append(nestedIDs, dep.ID)
		}
		view.Dependencies = depViews

		dependents, err := rq.ListTaskDependents(ctx, task.ID)
		if err != nil {
			return TaskView{}, err
		}
		dependentViews := make([]TaskView, 0, len(dependents))
		for _, dep := range dependents {
			dependentViews = append(dependentViews, taskToView(dep, false))
			nestedIDs = append(nestedIDs, dep.ID)
		}
		view.Dependents = dependentViews
	}

	if includeSet["external_refs"] {
		refs, err := rq.ListExternalRefsByEntity(ctx, sqlcgen.ListExternalRefsByEntityParams{
			EntityType: "task",
			EntityID:   task.ID,
		})
		if err != nil {
			return TaskView{}, err
		}
		if refs == nil {
			refs = []sqlcgen.ExternalRef{}
		}
		view.ExternalRefs = refs
	}

	if includeSet["subtasks"] {
		subs, err := rq.ListSubtasks(ctx, &task.ID)
		if err != nil {
			return TaskView{}, err
		}
		subViews := make([]TaskView, 0, len(subs))
		for _, sub := range subs {
			subViews = append(subViews, taskToView(sub, false))
			nestedIDs = append(nestedIDs, sub.ID)
		}
		view.Subtasks = subViews
	}

	blockedMap, err := s.store.ListBlockedTaskIDs(ctx, nestedIDs)
	if err != nil {
		return TaskView{}, err
	}
	lastEvents, err := s.store.GetLatestTaskEventIDs(ctx, nestedIDs)
	if err != nil {
		return TaskView{}, err
	}
	view.IsBlocked = blockedMap[view.ID]
	view.LastEventID = lastEvents[view.ID]
	for i := range view.Dependencies {
		view.Dependencies[i].IsBlocked = blockedMap[view.Dependencies[i].ID]
		view.Dependencies[i].LastEventID = lastEvents[view.Dependencies[i].ID]
	}
	for i := range view.Dependents {
		view.Dependents[i].IsBlocked = blockedMap[view.Dependents[i].ID]
		view.Dependents[i].LastEventID = lastEvents[view.Dependents[i].ID]
	}
	for i := range view.Subtasks {
		view.Subtasks[i].IsBlocked = blockedMap[view.Subtasks[i].ID]
		view.Subtasks[i].LastEventID = lastEvents[view.Subtasks[i].ID]
	}

	views := []TaskView{view}
	if err := enrichTaskViewsActors(ctx, rq, views); err != nil {
		return TaskView{}, err
	}
	if err := enrichTaskViewsParentReadableIDs(ctx, s.store, views); err != nil {
		return TaskView{}, err
	}
	return views[0], nil
}

// QueryTasks searches and filters tasks using store.QueryTasks with caller-relative resolution,
// batch actor enrichment, last_event_id, and optional include collections.
func (s *Service) QueryTasks(ctx context.Context, caller identity.Caller, input TaskQueryInput) (TaskQueryResult, error) {
	includeSet, err := parseIncludeSet(input.Include)
	if err != nil {
		return TaskQueryResult{}, err
	}

	rq := s.store.ReadQueries()
	q := input.TaskQuery
	if input.AssigneeMe {
		if q.Unassigned || (q.AssigneeID != "" && q.AssigneeID != caller.Actor.ID) {
			return TaskQueryResult{}, validationErr("assignee_me conflicts with unassigned or assignee_id")
		}
		q.AssigneeID = caller.Actor.ID
	}

	if q.ProjectID != "" {
		proj, err := resolveProject(ctx, rq, q.ProjectID)
		if err != nil {
			return TaskQueryResult{}, err
		}
		q.ProjectID = proj.ID
	}

	if q.ParentTaskID != "" {
		if q.TopLevelOnly {
			return TaskQueryResult{}, validationErr("top_level_only and parent_task_id cannot both be set")
		}
		var parent sqlcgen.Task
		if q.IncludeDeleted {
			parent, err = s.resolveTaskIncludeDeleted(ctx, rq, q.ParentTaskID)
		} else {
			parent, err = s.resolveTask(ctx, rq, q.ParentTaskID)
		}
		if err != nil {
			return TaskQueryResult{}, err
		}
		q.ParentTaskID = parent.ID
	}

	res, err := s.store.QueryTasks(ctx, q)
	if err != nil {
		if errors.Is(err, store.ErrInvalidQuery) {
			return TaskQueryResult{}, validationErr(err.Error())
		}
		return TaskQueryResult{}, err
	}

	views := make([]TaskView, 0, len(res.Tasks))
	taskIDs := make([]string, 0, len(res.Tasks))
	for _, row := range res.Tasks {
		views = append(views, taskToView(row.Task, row.IsBlocked))
		taskIDs = append(taskIDs, row.ID)
	}

	allEventTaskIDs := make([]string, 0, len(taskIDs))
	allEventTaskIDs = append(allEventTaskIDs, taskIDs...)

	if len(taskIDs) > 0 {
		if includeSet["labels"] {
			labelsMap, err := s.store.ListLabelsByTaskIDs(ctx, taskIDs)
			if err != nil {
				return TaskQueryResult{}, err
			}
			for i := range views {
				lbls := labelsMap[views[i].ID]
				if lbls == nil {
					lbls = []sqlcgen.Label{}
				}
				views[i].Labels = lbls
			}
		}

		if includeSet["external_refs"] {
			refsMap, err := s.store.ListExternalRefsByTaskIDs(ctx, taskIDs)
			if err != nil {
				return TaskQueryResult{}, err
			}
			for i := range views {
				refs := refsMap[views[i].ID]
				if refs == nil {
					refs = []sqlcgen.ExternalRef{}
				}
				views[i].ExternalRefs = refs
			}
		}

		if includeSet["dependencies"] {
			depsMap, dependentsMap, err := s.store.ListDependenciesByTaskIDs(ctx, taskIDs)
			if err != nil {
				return TaskQueryResult{}, err
			}
			for i := range views {
				dRows := depsMap[views[i].ID]
				dViews := make([]TaskView, 0, len(dRows))
				for _, r := range dRows {
					dViews = append(dViews, taskToView(r.Task, r.IsBlocked))
					allEventTaskIDs = append(allEventTaskIDs, r.ID)
				}
				views[i].Dependencies = dViews

				depRows := dependentsMap[views[i].ID]
				depViews := make([]TaskView, 0, len(depRows))
				for _, r := range depRows {
					depViews = append(depViews, taskToView(r.Task, r.IsBlocked))
					allEventTaskIDs = append(allEventTaskIDs, r.ID)
				}
				views[i].Dependents = depViews
			}
		}

		if includeSet["subtasks"] {
			subMap, err := s.store.ListSubtasksByParentIDs(ctx, taskIDs)
			if err != nil {
				return TaskQueryResult{}, err
			}
			for i := range views {
				sRows := subMap[views[i].ID]
				sViews := make([]TaskView, 0, len(sRows))
				for _, r := range sRows {
					sViews = append(sViews, taskToView(r.Task, r.IsBlocked))
					allEventTaskIDs = append(allEventTaskIDs, r.ID)
				}
				views[i].Subtasks = sViews
			}
		}

		lastEvents, err := s.store.GetLatestTaskEventIDs(ctx, allEventTaskIDs)
		if err != nil {
			return TaskQueryResult{}, err
		}
		for i := range views {
			views[i].LastEventID = lastEvents[views[i].ID]
			for j := range views[i].Dependencies {
				views[i].Dependencies[j].LastEventID = lastEvents[views[i].Dependencies[j].ID]
			}
			for j := range views[i].Dependents {
				views[i].Dependents[j].LastEventID = lastEvents[views[i].Dependents[j].ID]
			}
			for j := range views[i].Subtasks {
				views[i].Subtasks[j].LastEventID = lastEvents[views[i].Subtasks[j].ID]
			}
		}

		if err := enrichTaskViewsActors(ctx, rq, views); err != nil {
			return TaskQueryResult{}, err
		}
		if err := enrichTaskViewsParentReadableIDs(ctx, s.store, views); err != nil {
			return TaskQueryResult{}, err
		}
	}

	return TaskQueryResult{
		Tasks:      views,
		NextCursor: res.NextCursor,
		HasMore:    res.HasMore,
	}, nil
}

// PatchTask applies partial updates with mandatory optimistic concurrency control.
func (s *Service) PatchTask(ctx context.Context, caller identity.Caller, ref string, expectedVersion *int64, input PatchTaskInput) (TaskView, error) {
	if expectedVersion == nil {
		return TaskView{}, ErrPreconditionRequired
	}
	if input.Title != nil && strings.TrimSpace(*input.Title) == "" {
		return TaskView{}, validationErr("task title must not be empty")
	}
	if input.Status != nil && !validTaskStatuses[*input.Status] {
		return TaskView{}, validationErr(fmt.Sprintf("invalid status %q", *input.Status))
	}
	if input.Priority != nil && (*input.Priority < 0 || *input.Priority > 4) {
		return TaskView{}, validationErr("priority must be between 0 and 4")
	}

	now := time.Now().UnixMilli()
	var updated sqlcgen.Task
	var blocked bool
	var unblockedIDs []string
	var resultView TaskView
	var mutated bool

	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		task, err := s.resolveTask(ctx, q, ref)
		if err != nil {
			return err
		}
		if task.Version != *expectedVersion {
			return s.versionConflictErr(ctx, q, task, *expectedVersion)
		}

		parentTaskID := task.ParentTaskID
		if input.ParentTaskID.Set {
			if input.ParentTaskID.Value == nil || strings.TrimSpace(*input.ParentTaskID.Value) == "" {
				parentTaskID = nil
			} else {
				parent, err := s.resolveTask(ctx, q, *input.ParentTaskID.Value)
				if err != nil {
					return err
				}
				hasCycle, err := q.CheckParentTaskCycle(ctx, sqlcgen.CheckParentTaskCycleParams{
					TaskID:       task.ID,
					ParentTaskID: parent.ID,
				})
				if err != nil {
					return err
				}
				if hasCycle {
					return ErrHierarchyCycle
				}
				parentTaskID = &parent.ID
			}
		}

		title := task.Title
		if input.Title != nil {
			title = strings.TrimSpace(*input.Title)
		}
		desc := task.Description
		if input.Description != nil {
			desc = *input.Description
		}
		status := task.Status
		completedAt := task.CompletedAt
		if input.Status != nil {
			status = *input.Status
			if status == "done" && task.Status != "done" {
				completedAt = &now
			} else if status != "done" && task.Status == "done" {
				completedAt = nil
			}
		}
		priority := task.Priority
		if input.Priority != nil {
			priority = *input.Priority
		}

		assigneeID := task.AssigneeID
		if input.AssigneeID.Set {
			if input.AssigneeID.Value == nil || strings.TrimSpace(*input.AssigneeID.Value) == "" {
				assigneeID = nil
			} else {
				aid := strings.TrimSpace(*input.AssigneeID.Value)
				if _, err := q.GetActorByID(ctx, aid); err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						return validationErr(fmt.Sprintf("assignee actor %q not found", aid))
					}
					return err
				}
				assigneeID = &aid
			}
		}

		dueAt := task.DueAt
		if input.DueAt.Set {
			dueAt = input.DueAt.Value
		}
		startAt := task.StartAt
		if input.StartAt.Set {
			startAt = input.StartAt.Value
		}
		if startAt != nil && dueAt != nil && *startAt > *dueAt {
			return validationErr("start_at must be less than or equal to due_at")
		}
		pos := task.Position
		if input.Position != nil {
			pos = *input.Position
		}

		statusChanged := status != task.Status
		assigneeChanged := !optStrEqual(task.AssigneeID, assigneeID)
		parentChanged := !optStrEqual(task.ParentTaskID, parentTaskID)

		changedFields := make([]string, 0, 6)
		if title != task.Title {
			changedFields = append(changedFields, "title")
		}
		if desc != task.Description {
			changedFields = append(changedFields, "description")
		}
		if priority != task.Priority {
			changedFields = append(changedFields, "priority")
		}
		if !optInt64Equal(task.DueAt, dueAt) {
			changedFields = append(changedFields, "due_at")
		}
		if !optInt64Equal(task.StartAt, startAt) {
			changedFields = append(changedFields, "start_at")
		}
		if pos != task.Position {
			changedFields = append(changedFields, "position")
		}

		if !statusChanged && !assigneeChanged && !parentChanged && len(changedFields) == 0 {
			blocked, err = q.IsTaskBlocked(ctx, task.ID)
			if err != nil {
				return err
			}
			resultView, err = buildEnrichedSingleTaskView(ctx, q, task, blocked)
			return err
		}

		updated, err = q.UpdateTaskOCC(ctx, sqlcgen.UpdateTaskOCCParams{
			ParentTaskID: parentTaskID,
			Title:        title,
			Description:  desc,
			Status:       status,
			Priority:     priority,
			AssigneeID:   assigneeID,
			DueAt:        dueAt,
			StartAt:      startAt,
			Position:     pos,
			UpdatedBy:    caller.Actor.ID,
			UpdatedAt:    now,
			CompletedAt:  completedAt,
			ID:           task.ID,
			Version:      *expectedVersion,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				latest, gErr := q.GetTaskByID(ctx, task.ID)
				if gErr == nil {
					return s.versionConflictErr(ctx, q, latest, *expectedVersion)
				}
				return notFoundErr(fmt.Sprintf("task %q not found", ref))
			}
			return err
		}
		mutated = true

		if statusChanged {
			if err := appendTaskEvent(ctx, q, updated.ID, caller.Actor.ID, "task.status_changed", "activity", map[string]any{
				"from": task.Status,
				"to":   status,
			}, now); err != nil {
				return err
			}
		}

		if assigneeChanged {
			if err := appendTaskEvent(ctx, q, updated.ID, caller.Actor.ID, "task.assigned", "activity", map[string]any{
				"from": task.AssigneeID,
				"to":   assigneeID,
			}, now); err != nil {
				return err
			}
		}

		if parentChanged {
			if err := appendTaskEvent(ctx, q, updated.ID, caller.Actor.ID, "task.parent_changed", "activity", map[string]any{
				"from": task.ParentTaskID,
				"to":   parentTaskID,
			}, now); err != nil {
				return err
			}
		}

		if len(changedFields) > 0 {
			if err := appendTaskEvent(ctx, q, updated.ID, caller.Actor.ID, "task.updated", "activity", map[string]any{
				"fields": changedFields,
			}, now); err != nil {
				return err
			}
		}

		if isNonTerminalStatus(task.Status) && isTerminalStatus(status) {
			unblockedIDs, err = notifyUnblockedDependents(ctx, q, updated, caller.Actor.ID, now)
			if err != nil {
				return err
			}
		}

		blocked, err = q.IsTaskBlocked(ctx, updated.ID)
		if err != nil {
			return err
		}
		resultView, err = buildEnrichedSingleTaskView(ctx, q, updated, blocked)
		return err
	})
	if err != nil {
		return TaskView{}, err
	}
	if !mutated {
		return resultView, nil
	}

	s.broker.Notify(updated.ID)
	for _, uid := range unblockedIDs {
		s.broker.Notify(uid)
	}
	return resultView, nil
}

// CompleteTask marks a task as done with OCC.
func (s *Service) CompleteTask(ctx context.Context, caller identity.Caller, ref string, expectedVersion *int64) (TaskView, error) {
	status := "done"
	return s.PatchTask(ctx, caller, ref, expectedVersion, PatchTaskInput{
		Status: &status,
	})
}

// ReopenTask transitions a task back to todo (or an allowed open status) and clears completed_at.
func (s *Service) ReopenTask(ctx context.Context, caller identity.Caller, ref string, expectedVersion *int64, targetStatus string) (TaskView, error) {
	status := strings.TrimSpace(targetStatus)
	if status == "" {
		status = "todo"
	}
	if status != "backlog" && status != "todo" && status != "in_progress" {
		return TaskView{}, validationErr(fmt.Sprintf("reopen status must be backlog, todo, or in_progress, got %q", status))
	}
	return s.PatchTask(ctx, caller, ref, expectedVersion, PatchTaskInput{
		Status: &status,
	})
}

// AssignTask assigns a task to assigneeID with OCC.
func (s *Service) AssignTask(ctx context.Context, caller identity.Caller, ref string, expectedVersion *int64, assigneeID string) (TaskView, error) {
	aid := strings.TrimSpace(assigneeID)
	if aid == "" {
		return TaskView{}, validationErr("assignee_id is required")
	}
	return s.PatchTask(ctx, caller, ref, expectedVersion, PatchTaskInput{
		AssigneeID: PatchField[string]{Set: true, Value: &aid},
	})
}

// UnassignTask clears a task's assignee with OCC.
func (s *Service) UnassignTask(ctx context.Context, caller identity.Caller, ref string, expectedVersion *int64) (TaskView, error) {
	return s.PatchTask(ctx, caller, ref, expectedVersion, PatchTaskInput{
		AssigneeID: PatchField[string]{Set: true, Value: nil},
	})
}

// MoveTask repositions a task (optionally changing status) using fractional indexing
// and performs lazy rebalancing when spacing falls below 0.01.
func (s *Service) MoveTask(ctx context.Context, caller identity.Caller, ref string, expectedVersion *int64, input MoveTaskInput) (TaskView, error) {
	if expectedVersion == nil {
		return TaskView{}, ErrPreconditionRequired
	}
	if input.Status != nil && !validTaskStatuses[*input.Status] {
		return TaskView{}, validationErr(fmt.Sprintf("invalid status %q", *input.Status))
	}
	if input.Before != nil && input.After != nil && strings.TrimSpace(*input.Before) == strings.TrimSpace(*input.After) {
		return TaskView{}, validationErr("before and after must refer to different tasks")
	}

	now := time.Now().UnixMilli()
	var updated sqlcgen.Task
	var blocked bool
	var unblockedIDs []string
	var resultView TaskView

	err := s.store.WithWriteTxConn(ctx, func(conn *sql.Conn, q *sqlcgen.Queries) error {
		task, err := s.resolveTask(ctx, q, ref)
		if err != nil {
			return err
		}
		if task.Version != *expectedVersion {
			return s.versionConflictErr(ctx, q, task, *expectedVersion)
		}

		targetStatus := task.Status
		if input.Status != nil {
			targetStatus = *input.Status
		}

		var beforeID, afterID string
		if input.Before != nil && strings.TrimSpace(*input.Before) != "" {
			bt, err := s.resolveTask(ctx, q, *input.Before)
			if err != nil {
				return err
			}
			if bt.ID == task.ID {
				return validationErr("before task cannot be the task being moved")
			}
			beforeID = bt.ID
		}
		if input.After != nil && strings.TrimSpace(*input.After) != "" {
			at, err := s.resolveTask(ctx, q, *input.After)
			if err != nil {
				return err
			}
			if at.ID == task.ID {
				return validationErr("after task cannot be the task being moved")
			}
			afterID = at.ID
		}

		rows, err := q.ListTaskPositions(ctx, sqlcgen.ListTaskPositionsParams{
			ProjectID: task.ProjectID,
			Status:    targetStatus,
		})
		if err != nil {
			return err
		}

		others := make([]sqlcgen.ListTaskPositionsRow, 0, len(rows))
		for _, r := range rows {
			if r.ID != task.ID {
				others = append(others, r)
			}
		}

		newPos, rebalanceOrder, err := computeMovePosition(task.ID, others, beforeID, afterID, input.Position)
		if err != nil {
			return err
		}

		if len(rebalanceOrder) > 0 {
			for idx, itemID := range rebalanceOrder {
				rebalPos := float64(idx + 1)
				if itemID == task.ID {
					newPos = rebalPos
					continue
				}
				if _, err := conn.ExecContext(ctx, `UPDATE tasks SET position = ?, version = version + 1, updated_at = ? WHERE id = ?`, rebalPos, now, itemID); err != nil {
					return err
				}
			}
		}

		completedAt := task.CompletedAt
		if targetStatus == "done" && task.Status != "done" {
			completedAt = &now
		} else if targetStatus != "done" && task.Status == "done" {
			completedAt = nil
		}

		updated, err = q.UpdateTaskOCC(ctx, sqlcgen.UpdateTaskOCCParams{
			ParentTaskID: task.ParentTaskID,
			Title:        task.Title,
			Description:  task.Description,
			Status:       targetStatus,
			Priority:     task.Priority,
			AssigneeID:   task.AssigneeID,
			DueAt:        task.DueAt,
			StartAt:      task.StartAt,
			Position:     newPos,
			UpdatedBy:    caller.Actor.ID,
			UpdatedAt:    now,
			CompletedAt:  completedAt,
			ID:           task.ID,
			Version:      *expectedVersion,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				latest, gErr := q.GetTaskByID(ctx, task.ID)
				if gErr == nil {
					return s.versionConflictErr(ctx, q, latest, *expectedVersion)
				}
				return notFoundErr(fmt.Sprintf("task %q not found", ref))
			}
			return err
		}

		if targetStatus != task.Status {
			if err := appendTaskEvent(ctx, q, updated.ID, caller.Actor.ID, "task.status_changed", "activity", map[string]any{
				"from": task.Status,
				"to":   targetStatus,
			}, now); err != nil {
				return err
			}
		}

		if err := appendTaskEvent(ctx, q, updated.ID, caller.Actor.ID, "task.moved", "activity", map[string]any{
			"from_status": task.Status,
			"to_status":   targetStatus,
			"position":    updated.Position,
		}, now); err != nil {
			return err
		}

		if isNonTerminalStatus(task.Status) && isTerminalStatus(targetStatus) {
			unblockedIDs, err = notifyUnblockedDependents(ctx, q, updated, caller.Actor.ID, now)
			if err != nil {
				return err
			}
		}

		blocked, err = q.IsTaskBlocked(ctx, updated.ID)
		if err != nil {
			return err
		}
		resultView, err = buildEnrichedSingleTaskView(ctx, q, updated, blocked)
		return err
	})
	if err != nil {
		return TaskView{}, err
	}

	s.broker.Notify(updated.ID)
	for _, uid := range unblockedIDs {
		s.broker.Notify(uid)
	}
	return resultView, nil
}

func computeMovePosition(
	movingID string,
	others []sqlcgen.ListTaskPositionsRow,
	beforeID string,
	afterID string,
	explicitPos *float64,
) (newPos float64, rebalanceOrder []string, err error) {
	if explicitPos != nil {
		return *explicitPos, nil, nil
	}

	findIdx := func(id string) int {
		for i, r := range others {
			if r.ID == id {
				return i
			}
		}
		return -1
	}

	switch {
	case beforeID != "" && afterID != "":
		afterIdx := findIdx(afterID)
		beforeIdx := findIdx(beforeID)
		if afterIdx == -1 || beforeIdx == -1 {
			return 0, nil, validationErr("before and after tasks must belong to the target project and status")
		}
		if afterIdx >= beforeIdx {
			return 0, nil, validationErr("after task must precede before task")
		}
		// Place immediately after afterIdx (or midpoint with next item).
		leftPos := others[afterIdx].Position
		rightPos := others[afterIdx+1].Position
		if rightPos-leftPos < minPositionSpacing || math.Abs((leftPos+rightPos)/2.0-leftPos) == 0 {
			return 0, insertAtIndex(others, movingID, afterIdx+1), nil
		}
		return (leftPos + rightPos) / 2.0, nil, nil

	case afterID != "":
		afterIdx := findIdx(afterID)
		if afterIdx == -1 {
			return 0, nil, validationErr("after task must belong to the target project and status")
		}
		if afterIdx == len(others)-1 {
			return others[afterIdx].Position + 1.0, nil, nil
		}
		leftPos := others[afterIdx].Position
		rightPos := others[afterIdx+1].Position
		if rightPos-leftPos < minPositionSpacing || (leftPos+rightPos)/2.0 == leftPos || (leftPos+rightPos)/2.0 == rightPos {
			return 0, insertAtIndex(others, movingID, afterIdx+1), nil
		}
		return (leftPos + rightPos) / 2.0, nil, nil

	case beforeID != "":
		beforeIdx := findIdx(beforeID)
		if beforeIdx == -1 {
			return 0, nil, validationErr("before task must belong to the target project and status")
		}
		if beforeIdx == 0 {
			return others[0].Position - 1.0, nil, nil
		}
		leftPos := others[beforeIdx-1].Position
		rightPos := others[beforeIdx].Position
		if rightPos-leftPos < minPositionSpacing || (leftPos+rightPos)/2.0 == leftPos || (leftPos+rightPos)/2.0 == rightPos {
			return 0, insertAtIndex(others, movingID, beforeIdx), nil
		}
		return (leftPos + rightPos) / 2.0, nil, nil

	default:
		if len(others) == 0 {
			return 1.0, nil, nil
		}
		return others[len(others)-1].Position + 1.0, nil, nil
	}
}

func insertAtIndex(others []sqlcgen.ListTaskPositionsRow, movingID string, idx int) []string {
	order := make([]string, 0, len(others)+1)
	for i := 0; i < len(others); i++ {
		if i == idx {
			order = append(order, movingID)
		}
		order = append(order, others[i].ID)
	}
	if idx >= len(others) {
		order = append(order, movingID)
	}
	return order
}

// DeleteTask soft-deletes a task with mandatory OCC.
func (s *Service) DeleteTask(ctx context.Context, caller identity.Caller, ref string, expectedVersion *int64) (TaskView, error) {
	if expectedVersion == nil {
		return TaskView{}, ErrPreconditionRequired
	}

	now := time.Now().UnixMilli()
	var deleted sqlcgen.Task
	var unblockedIDs []string
	var resultView TaskView

	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		task, err := s.resolveTask(ctx, q, ref)
		if err != nil {
			return err
		}
		if task.Version != *expectedVersion {
			return s.versionConflictErr(ctx, q, task, *expectedVersion)
		}

		delAt := now
		deleted, err = q.SoftDeleteTask(ctx, sqlcgen.SoftDeleteTaskParams{
			DeletedAt: &delAt,
			UpdatedBy: caller.Actor.ID,
			UpdatedAt: now,
			ID:        task.ID,
			Version:   *expectedVersion,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				latest, gErr := q.GetTaskByID(ctx, task.ID)
				if gErr == nil {
					return s.versionConflictErr(ctx, q, latest, *expectedVersion)
				}
				return notFoundErr(fmt.Sprintf("task %q not found", ref))
			}
			return err
		}

		if err := appendTaskEvent(ctx, q, deleted.ID, caller.Actor.ID, "task.deleted", "activity", map[string]any{
			"deleted_at": delAt,
		}, now); err != nil {
			return err
		}

		if isNonTerminalStatus(task.Status) {
			unblockedIDs, err = notifyUnblockedDependents(ctx, q, deleted, caller.Actor.ID, now)
			if err != nil {
				return err
			}
		}

		blocked, err := q.IsTaskBlocked(ctx, deleted.ID)
		if err != nil {
			return err
		}
		resultView, err = buildEnrichedSingleTaskView(ctx, q, deleted, blocked)
		return err
	})
	if err != nil {
		return TaskView{}, err
	}

	s.broker.Notify(deleted.ID)
	for _, uid := range unblockedIDs {
		s.broker.Notify(uid)
	}
	return resultView, nil
}

// RestoreTask restores a soft-deleted task with mandatory OCC.
func (s *Service) RestoreTask(ctx context.Context, caller identity.Caller, ref string, expectedVersion *int64) (TaskView, error) {
	if expectedVersion == nil {
		return TaskView{}, ErrPreconditionRequired
	}

	now := time.Now().UnixMilli()
	var restored sqlcgen.Task
	var resultView TaskView

	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		task, err := s.resolveTaskIncludeDeleted(ctx, q, ref)
		if err != nil {
			return err
		}
		if task.DeletedAt == nil {
			return conflictErr(fmt.Sprintf("task %q is not deleted", ref))
		}
		if task.Version != *expectedVersion {
			return s.versionConflictErr(ctx, q, task, *expectedVersion)
		}

		restored, err = q.RestoreTask(ctx, sqlcgen.RestoreTaskParams{
			UpdatedBy: caller.Actor.ID,
			UpdatedAt: now,
			ID:        task.ID,
			Version:   *expectedVersion,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				latest, gErr := q.GetTaskByIDIncludeDeleted(ctx, task.ID)
				if gErr == nil {
					if latest.DeletedAt == nil {
						return conflictErr(fmt.Sprintf("task %q is not deleted", ref))
					}
					return s.versionConflictErr(ctx, q, latest, *expectedVersion)
				}
				return notFoundErr(fmt.Sprintf("task %q not found", ref))
			}
			return err
		}

		if err := appendTaskEvent(ctx, q, restored.ID, caller.Actor.ID, "task.restored", "activity", map[string]any{
			"restored_at": now,
		}, now); err != nil {
			return err
		}

		blocked, err := q.IsTaskBlocked(ctx, restored.ID)
		if err != nil {
			return err
		}
		resultView, err = buildEnrichedSingleTaskView(ctx, q, restored, blocked)
		return err
	})
	if err != nil {
		return TaskView{}, err
	}

	s.broker.Notify(restored.ID)
	return resultView, nil
}

// CreateLabel creates or updates a label by name.
func (s *Service) CreateLabel(ctx context.Context, name string, color *string) (sqlcgen.Label, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return sqlcgen.Label{}, validationErr("label name is required")
	}

	id, err := store.NewUUIDv7()
	if err != nil {
		return sqlcgen.Label{}, err
	}
	now := time.Now().UnixMilli()

	var lbl sqlcgen.Label
	err = s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		var txErr error
		lbl, txErr = q.UpsertLabel(ctx, sqlcgen.UpsertLabelParams{
			ID:        id,
			Name:      trimmed,
			Color:     color,
			CreatedAt: now,
		})
		return txErr
	})
	if err != nil {
		return sqlcgen.Label{}, err
	}
	return lbl, nil
}

// ListLabels returns all labels ordered by name.
func (s *Service) ListLabels(ctx context.Context) ([]sqlcgen.Label, error) {
	return s.store.ReadQueries().ListLabels(ctx)
}

// UpdateLabelInput defines mutable fields for updating a label.
type UpdateLabelInput struct {
	Name  *string            `json:"name"`
	Color PatchField[string] `json:"color"`
}

// UpdateLabel updates a label's name and/or color by ID or name.
func (s *Service) UpdateLabel(ctx context.Context, idOrName string, input UpdateLabelInput) (sqlcgen.Label, error) {
	if input.Name != nil && strings.TrimSpace(*input.Name) == "" {
		return sqlcgen.Label{}, validationErr("label name must not be empty")
	}
	if input.Name == nil && !input.Color.Set {
		return sqlcgen.Label{}, validationErr("at least one label field (name or color) must be provided")
	}

	var updated sqlcgen.Label
	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		lbl, err := resolveLabel(ctx, q, idOrName)
		if err != nil {
			return err
		}
		name := lbl.Name
		if input.Name != nil {
			name = strings.TrimSpace(*input.Name)
		}
		color := lbl.Color
		if input.Color.Set {
			color = input.Color.Value
		}
		updated, err = q.UpdateLabel(ctx, sqlcgen.UpdateLabelParams{
			Name:  name,
			Color: color,
			ID:    lbl.ID,
		})
		if err != nil {
			if isUniqueConstraintErr(err) {
				return conflictErr(fmt.Sprintf("label name %q already exists", name))
			}
			return err
		}
		return nil
	})
	if err != nil {
		return sqlcgen.Label{}, err
	}
	return updated, nil
}

// DeleteLabel deletes a label by ID or name.
func (s *Service) DeleteLabel(ctx context.Context, idOrName string) error {
	return s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		lbl, err := resolveLabel(ctx, q, idOrName)
		if err != nil {
			return err
		}
		_, err = q.DeleteLabel(ctx, lbl.ID)
		return err
	})
}

func resolveLabel(ctx context.Context, q *sqlcgen.Queries, idOrName string) (sqlcgen.Label, error) {
	ref := strings.TrimSpace(idOrName)
	if ref == "" {
		return sqlcgen.Label{}, validationErr("label reference must not be empty")
	}
	lbl, err := q.GetLabelByID(ctx, ref)
	if err == nil {
		return lbl, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.Label{}, err
	}
	lbl, err = q.GetLabelByName(ctx, ref)
	if err == nil {
		return lbl, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.Label{}, notFoundErr(fmt.Sprintf("label %q not found", idOrName))
	}
	return sqlcgen.Label{}, err
}

// AddTaskLabels ensures labels exist and attaches them to the task.
func (s *Service) AddTaskLabels(ctx context.Context, caller identity.Caller, ref string, labels []string, idem *IdempotencyInput) (AddTaskLabelsResult, error) {
	if replay, err := s.checkIdempotencyRead(ctx, caller.Actor.ID, idem); err != nil {
		return AddTaskLabelsResult{}, err
	} else if replay != nil {
		return AddTaskLabelsResult{Replayed: replay}, nil
	}

	if len(labels) == 0 {
		return AddTaskLabelsResult{}, validationErr("at least one label is required")
	}
	cleaned := make([]string, 0, len(labels))
	for _, raw := range labels {
		name := strings.TrimSpace(raw)
		if name == "" {
			return AddTaskLabelsResult{}, validationErr("label name must not be empty")
		}
		cleaned = append(cleaned, name)
	}

	now := time.Now().UnixMilli()
	var (
		taskID      string
		result      []sqlcgen.Label
		addedLabels []string
		replayed    *IdempotencyReplay
	)

	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		if replay, err := checkIdempotencyTx(ctx, q, caller.Actor.ID, idem); err != nil {
			return err
		} else if replay != nil {
			replayed = replay
			return nil
		}

		task, err := s.resolveTask(ctx, q, ref)
		if err != nil {
			return err
		}
		taskID = task.ID

		for _, name := range cleaned {
			lid, idErr := store.NewUUIDv7()
			if idErr != nil {
				return idErr
			}
			lbl, lErr := q.UpsertLabel(ctx, sqlcgen.UpsertLabelParams{
				ID:        lid,
				Name:      name,
				CreatedAt: now,
			})
			if lErr != nil {
				return lErr
			}
			n, aErr := q.AttachTaskLabel(ctx, sqlcgen.AttachTaskLabelParams{
				TaskID:  task.ID,
				LabelID: lbl.ID,
			})
			if aErr != nil {
				return aErr
			}
			if n > 0 {
				addedLabels = append(addedLabels, lbl.Name)
			}
		}

		if len(addedLabels) > 0 {
			if err := appendTaskEvent(ctx, q, task.ID, caller.Actor.ID, "task.labels_added", "activity", map[string]any{
				"labels": addedLabels,
			}, now); err != nil {
				return err
			}
		}

		result, err = q.ListTaskLabels(ctx, task.ID)
		if err != nil {
			return err
		}

		return saveIdempotencyTx(ctx, q, caller.Actor.ID, idem, http.StatusOK, map[string]any{
			"labels": result,
		}, now)
	})
	if err != nil {
		return AddTaskLabelsResult{}, err
	}
	if replayed != nil {
		return AddTaskLabelsResult{Replayed: replayed}, nil
	}

	if len(addedLabels) > 0 {
		s.broker.Notify(taskID)
	}
	return AddTaskLabelsResult{Labels: result}, nil
}

// RemoveTaskLabel detaches a label from a task.
func (s *Service) RemoveTaskLabel(ctx context.Context, caller identity.Caller, ref string, labelName string) error {
	trimmed := strings.TrimSpace(labelName)
	if trimmed == "" {
		return validationErr("label name is required")
	}

	now := time.Now().UnixMilli()
	var taskID string
	var removed bool

	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		task, err := s.resolveTask(ctx, q, ref)
		if err != nil {
			return err
		}
		taskID = task.ID

		lbl, err := resolveLabel(ctx, q, trimmed)
		if err != nil {
			return err
		}

		n, err := q.DetachTaskLabel(ctx, sqlcgen.DetachTaskLabelParams{
			TaskID:  task.ID,
			LabelID: lbl.ID,
		})
		if err != nil {
			return err
		}

		if n > 0 {
			removed = true
			return appendTaskEvent(ctx, q, task.ID, caller.Actor.ID, "task.label_removed", "activity", map[string]any{
				"label": lbl.Name,
			}, now)
		}
		return nil
	})
	if err != nil {
		return err
	}

	if removed {
		s.broker.Notify(taskID)
	}
	return nil
}

// AddDependency adds a blocking dependency (task depends on dependsOnRef) after checking for cycles.
func (s *Service) AddDependency(ctx context.Context, caller identity.Caller, ref string, dependsOnRef string, idem *IdempotencyInput) (AddDependencyResult, error) {
	if replay, err := s.checkIdempotencyRead(ctx, caller.Actor.ID, idem); err != nil {
		return AddDependencyResult{}, err
	} else if replay != nil {
		return AddDependencyResult{Replayed: replay}, nil
	}

	now := time.Now().UnixMilli()
	var (
		taskID   string
		added    bool
		depsView DependenciesView
		replayed *IdempotencyReplay
	)

	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		if replay, err := checkIdempotencyTx(ctx, q, caller.Actor.ID, idem); err != nil {
			return err
		} else if replay != nil {
			replayed = replay
			return nil
		}

		task, err := s.resolveTask(ctx, q, ref)
		if err != nil {
			return err
		}
		dep, err := s.resolveTask(ctx, q, dependsOnRef)
		if err != nil {
			return err
		}
		taskID = task.ID

		hasCycle, err := q.CheckDependencyCycle(ctx, sqlcgen.CheckDependencyCycleParams{
			TaskID:          task.ID,
			DependsOnTaskID: dep.ID,
		})
		if err != nil {
			return err
		}
		if hasCycle {
			return ErrDependencyCycle
		}

		n, err := q.AddTaskDependency(ctx, sqlcgen.AddTaskDependencyParams{
			TaskID:          task.ID,
			DependsOnTaskID: dep.ID,
			CreatedAt:       now,
		})
		if err != nil {
			return err
		}
		if n > 0 {
			added = true
			if err := appendTaskEvent(ctx, q, task.ID, caller.Actor.ID, "task.dependency_added", "activity", map[string]any{
				"depends_on_task_id": dep.ID,
				"depends_on_number":  dep.Number,
			}, now); err != nil {
				return err
			}
		}

		depsView, err = buildDependenciesView(ctx, q, task.ID)
		if err != nil {
			return err
		}

		return saveIdempotencyTx(ctx, q, caller.Actor.ID, idem, http.StatusCreated, depsView, now)
	})
	if err != nil {
		return AddDependencyResult{}, err
	}
	if replayed != nil {
		return AddDependencyResult{Replayed: replayed}, nil
	}

	if added {
		s.broker.Notify(taskID)
	}
	return AddDependencyResult{Dependencies: depsView}, nil
}

// RemoveDependency removes a dependency edge between two tasks.
func (s *Service) RemoveDependency(ctx context.Context, caller identity.Caller, ref string, dependsOnRef string) error {
	now := time.Now().UnixMilli()
	var taskID string
	var removed bool

	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		task, err := s.resolveTask(ctx, q, ref)
		if err != nil {
			return err
		}
		dep, err := s.resolveTask(ctx, q, dependsOnRef)
		if err != nil {
			return err
		}
		taskID = task.ID

		n, err := q.RemoveTaskDependency(ctx, sqlcgen.RemoveTaskDependencyParams{
			TaskID:          task.ID,
			DependsOnTaskID: dep.ID,
		})
		if err != nil {
			return err
		}
		if n > 0 {
			removed = true
			if err := appendTaskEvent(ctx, q, task.ID, caller.Actor.ID, "task.dependency_removed", "activity", map[string]any{
				"depends_on_task_id": dep.ID,
				"depends_on_number":  dep.Number,
			}, now); err != nil {
				return err
			}

			if dep.DeletedAt == nil && isNonTerminalStatus(dep.Status) &&
				task.DeletedAt == nil && isNonTerminalStatus(task.Status) {
				blocked, err := q.IsTaskBlocked(ctx, task.ID)
				if err != nil {
					return err
				}
				if !blocked {
					if err := appendTaskEvent(ctx, q, task.ID, caller.Actor.ID, "task.unblocked", "activity", map[string]any{
						"unblocked_by_task_id": dep.ID,
						"unblocked_by_number":  dep.Number,
					}, now); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	if removed {
		s.broker.Notify(taskID)
	}
	return nil
}

// ListDependencies returns tasks that ref depends on and tasks depending on ref.
func (s *Service) ListDependencies(ctx context.Context, ref string) (DependenciesView, error) {
	rq := s.store.ReadQueries()
	task, err := s.resolveTask(ctx, rq, ref)
	if err != nil {
		return DependenciesView{}, err
	}
	return buildDependenciesView(ctx, rq, task.ID)
}

func buildDependenciesView(ctx context.Context, q *sqlcgen.Queries, taskID string) (DependenciesView, error) {
	deps, err := q.ListTaskDependencies(ctx, taskID)
	if err != nil {
		return DependenciesView{}, err
	}
	dependents, err := q.ListTaskDependents(ctx, taskID)
	if err != nil {
		return DependenciesView{}, err
	}

	toViews := func(rows []sqlcgen.Task) ([]TaskView, error) {
		out := make([]TaskView, 0, len(rows))
		for _, r := range rows {
			b, bErr := q.IsTaskBlocked(ctx, r.ID)
			if bErr != nil {
				return nil, bErr
			}
			v, vErr := buildEnrichedSingleTaskView(ctx, q, r, b)
			if vErr != nil {
				return nil, vErr
			}
			out = append(out, v)
		}
		return out, nil
	}

	depViews, err := toViews(deps)
	if err != nil {
		return DependenciesView{}, err
	}
	dependentViews, err := toViews(dependents)
	if err != nil {
		return DependenciesView{}, err
	}

	return DependenciesView{
		Dependencies: depViews,
		Dependents:   dependentViews,
	}, nil
}

// AddComment appends a comment.created event (optionally threaded via parentEventID) and wakes /wait subscribers.
func (s *Service) AddComment(ctx context.Context, caller identity.Caller, ref string, body string, parentEventID *int64, idem *IdempotencyInput) (AddCommentResult, error) {
	if replay, err := s.checkIdempotencyRead(ctx, caller.Actor.ID, idem); err != nil {
		return AddCommentResult{}, err
	} else if replay != nil {
		return AddCommentResult{Replayed: replay}, nil
	}

	if strings.TrimSpace(body) == "" {
		return AddCommentResult{}, validationErr("comment body is required")
	}
	if parentEventID != nil && *parentEventID <= 0 {
		return AddCommentResult{}, validationErr("parent_event_id must be positive")
	}

	now := time.Now().UnixMilli()
	var (
		evView   EventView
		replayed *IdempotencyReplay
	)

	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		if replay, err := checkIdempotencyTx(ctx, q, caller.Actor.ID, idem); err != nil {
			return err
		} else if replay != nil {
			replayed = replay
			return nil
		}

		task, err := s.resolveTask(ctx, q, ref)
		if err != nil {
			return err
		}

		if parentEventID != nil {
			parent, err := q.GetEventByID(ctx, *parentEventID)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return notFoundErr(fmt.Sprintf("parent comment event %d not found", *parentEventID))
				}
				return err
			}
			if parent.TaskID == nil || *parent.TaskID != task.ID {
				return validationErr("parent_event_id does not belong to this task")
			}
			if parent.Category != "comment" {
				return validationErr("parent_event_id must refer to a comment event")
			}
			if parent.DeletedAt != nil {
				return conflictErr("cannot reply to a deleted comment")
			}
		}

		payloadBytes, err := json.Marshal(map[string]any{"body": body})
		if err != nil {
			return err
		}

		ev, err := q.AppendEvent(ctx, sqlcgen.AppendEventParams{
			Type:          "comment.created",
			EntityType:    "task",
			EntityID:      task.ID,
			TaskID:        &task.ID,
			ActorID:       caller.Actor.ID,
			Category:      "comment",
			Payload:       string(payloadBytes),
			CreatedAt:     now,
			ParentEventID: parentEventID,
		})
		if err != nil {
			return err
		}

		views, err := enrichEventViews(ctx, q, []sqlcgen.Event{ev})
		if err != nil {
			return err
		}
		evView = views[0]

		return saveIdempotencyTx(ctx, q, caller.Actor.ID, idem, http.StatusCreated, evView, now)
	})
	if err != nil {
		return AddCommentResult{}, err
	}
	if replayed != nil {
		return AddCommentResult{Replayed: replayed}, nil
	}

	s.broker.Notify(evView.EntityID)
	return AddCommentResult{Event: evView}, nil
}

// UpdateComment edits an existing non-deleted comment event and appends a comment.updated activity event.
func (s *Service) UpdateComment(ctx context.Context, caller identity.Caller, ref string, eventID int64, body string) (EventView, error) {
	if eventID <= 0 {
		return EventView{}, validationErr("event_id must be positive")
	}
	if strings.TrimSpace(body) == "" {
		return EventView{}, validationErr("comment body is required")
	}

	now := time.Now().UnixMilli()
	var (
		taskID string
		evView EventView
	)

	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		task, err := s.resolveTask(ctx, q, ref)
		if err != nil {
			return err
		}
		taskID = task.ID

		existing, err := q.GetEventByID(ctx, eventID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return notFoundErr(fmt.Sprintf("comment %d not found", eventID))
			}
			return err
		}
		if existing.TaskID == nil || *existing.TaskID != task.ID {
			return notFoundErr(fmt.Sprintf("comment %d not found on task %q", eventID, ref))
		}
		if existing.Category != "comment" {
			return conflictErr(fmt.Sprintf("event %d is not a comment", eventID))
		}
		if existing.DeletedAt != nil {
			return conflictErr(fmt.Sprintf("comment %d has been deleted", eventID))
		}

		payloadBytes, err := json.Marshal(map[string]any{"body": body})
		if err != nil {
			return err
		}

		updated, err := q.UpdateCommentEvent(ctx, sqlcgen.UpdateCommentEventParams{
			Payload:  string(payloadBytes),
			EditedAt: &now,
			ID:       eventID,
			TaskID:   &task.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return conflictErr(fmt.Sprintf("comment %d cannot be updated", eventID))
			}
			return err
		}

		if err := appendTaskEvent(ctx, q, task.ID, caller.Actor.ID, "comment.updated", "activity", map[string]any{
			"event_id": eventID,
		}, now); err != nil {
			return err
		}

		views, err := enrichEventViews(ctx, q, []sqlcgen.Event{updated})
		if err != nil {
			return err
		}
		evView = views[0]
		return nil
	})
	if err != nil {
		return EventView{}, err
	}

	s.broker.Notify(taskID)
	return evView, nil
}

// DeleteComment soft-deletes an existing comment event, redacts its body, and appends a comment.deleted activity event.
func (s *Service) DeleteComment(ctx context.Context, caller identity.Caller, ref string, eventID int64) error {
	if eventID <= 0 {
		return validationErr("event_id must be positive")
	}

	now := time.Now().UnixMilli()
	var taskID string

	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		task, err := s.resolveTask(ctx, q, ref)
		if err != nil {
			return err
		}
		taskID = task.ID

		existing, err := q.GetEventByID(ctx, eventID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return notFoundErr(fmt.Sprintf("comment %d not found", eventID))
			}
			return err
		}
		if existing.TaskID == nil || *existing.TaskID != task.ID {
			return notFoundErr(fmt.Sprintf("comment %d not found on task %q", eventID, ref))
		}
		if existing.Category != "comment" {
			return conflictErr(fmt.Sprintf("event %d is not a comment", eventID))
		}
		if existing.DeletedAt != nil {
			return conflictErr(fmt.Sprintf("comment %d is already deleted", eventID))
		}

		if _, err := q.SoftDeleteCommentEvent(ctx, sqlcgen.SoftDeleteCommentEventParams{
			Payload:   `{"body":"","deleted":true}`,
			DeletedAt: &now,
			ID:        eventID,
			TaskID:    &task.ID,
		}); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return conflictErr(fmt.Sprintf("comment %d cannot be deleted", eventID))
			}
			return err
		}

		return appendTaskEvent(ctx, q, task.ID, caller.Actor.ID, "comment.deleted", "activity", map[string]any{
			"event_id": eventID,
		}, now)
	})
	if err != nil {
		return err
	}

	s.broker.Notify(taskID)
	return nil
}

// QueryTaskEvents returns ordered enriched events for a task after afterID.
func (s *Service) QueryTaskEvents(ctx context.Context, ref string, afterID int64, category string, limit int) ([]EventView, error) {
	if afterID < 0 {
		return nil, validationErr("after must be non-negative")
	}

	var catPtr *string
	if trimmed := strings.TrimSpace(category); trimmed != "" {
		if !validEventCategories[trimmed] {
			return nil, validationErr(fmt.Sprintf("invalid event category %q", trimmed))
		}
		catPtr = &trimmed
	}

	if limit <= 0 {
		limit = defaultEventQueryLimit
	} else if limit > maxEventQueryLimit {
		limit = maxEventQueryLimit
	}

	rq := s.store.ReadQueries()
	task, err := s.resolveTask(ctx, rq, ref)
	if err != nil {
		return nil, err
	}

	events, err := rq.ListTaskEvents(ctx, sqlcgen.ListTaskEventsParams{
		TaskID:     task.ID,
		AfterID:    afterID,
		Category:   catPtr,
		LimitCount: int64(limit),
	})
	if err != nil {
		return nil, err
	}
	return enrichEventViews(ctx, rq, events)
}

// WaitForTaskEvents blocks until new events appear after afterEventID or timeout expires.
// When timeoutMS is nil, defaultWaitTimeout (30s) is used; when *timeoutMS == 0, it polls once without blocking.
// If the server is shutting down, it exits promptly with ErrShuttingDown.
func (s *Service) WaitForTaskEvents(ctx context.Context, ref string, afterEventID int64, timeoutMS *int64) (WaitResult, error) {
	if afterEventID < 0 {
		return WaitResult{}, validationErr("after must be non-negative")
	}
	if timeoutMS != nil && *timeoutMS < 0 {
		return WaitResult{}, validationErr("timeout_ms must be non-negative")
	}
	if s.isShuttingDown() {
		return WaitResult{}, ErrShuttingDown
	}

	rq := s.store.ReadQueries()
	task, err := s.resolveTask(ctx, rq, ref)
	if err != nil {
		return WaitResult{}, err
	}

	queryEvents := func() ([]EventView, error) {
		events, qErr := rq.ListTaskEvents(ctx, sqlcgen.ListTaskEventsParams{
			TaskID:     task.ID,
			AfterID:    afterEventID,
			Category:   nil,
			LimitCount: maxEventQueryLimit,
		})
		if qErr != nil {
			return nil, qErr
		}
		if len(events) == 0 {
			return []EventView{}, nil
		}
		return enrichEventViews(ctx, rq, events)
	}

	events, err := queryEvents()
	if err != nil {
		return WaitResult{}, err
	}
	if len(events) > 0 {
		return WaitResult{Reason: "event", Events: events}, nil
	}

	if timeoutMS != nil && *timeoutMS == 0 {
		return WaitResult{Reason: "timeout", Events: []EventView{}}, nil
	}

	timeout := defaultWaitTimeout
	if timeoutMS != nil {
		timeout = time.Duration(*timeoutMS) * time.Millisecond
		if timeout > maxWaitTimeout {
			timeout = maxWaitTimeout
		}
	}

	if s.waitSem != nil {
		select {
		case s.waitSem <- struct{}{}:
			defer func() { <-s.waitSem }()
		default:
			return WaitResult{}, ErrTooManyWaiters
		}
	}

	ch, unsub := s.broker.Subscribe(task.ID)
	defer unsub()

	// Re-check after subscribing to close the race window between initial read and subscribe.
	events, err = queryEvents()
	if err != nil {
		return WaitResult{}, err
	}
	if len(events) > 0 {
		return WaitResult{Reason: "event", Events: events}, nil
	}

	if s.isShuttingDown() {
		return WaitResult{}, ErrShuttingDown
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	pollTicker := time.NewTicker(250 * time.Millisecond)
	defer pollTicker.Stop()

	for {
		select {
		case <-s.shutdownCh:
			return WaitResult{}, ErrShuttingDown
		case <-ctx.Done():
			return WaitResult{}, ctx.Err()
		case <-timer.C:
			return WaitResult{Reason: "timeout", Events: []EventView{}}, nil
		case <-ch:
			events, err = queryEvents()
			if err != nil {
				return WaitResult{}, err
			}
			if len(events) > 0 {
				return WaitResult{Reason: "event", Events: events}, nil
			}
		case <-pollTicker.C:
			events, err = queryEvents()
			if err != nil {
				return WaitResult{}, err
			}
			if len(events) > 0 {
				return WaitResult{Reason: "event", Events: events}, nil
			}
		}
	}
}

func buildEnrichedSingleTaskView(ctx context.Context, q *sqlcgen.Queries, t sqlcgen.Task, isBlocked bool) (TaskView, error) {
	view := taskToView(t, isBlocked)
	if t.ParentTaskID != nil && *t.ParentTaskID != "" {
		parent, err := q.GetTaskByIDIncludeDeleted(ctx, *t.ParentTaskID)
		if err == nil {
			readable := fmt.Sprintf("TASK-%d", parent.Number)
			view.ParentReadableID = &readable
		} else if !errors.Is(err, sql.ErrNoRows) {
			return TaskView{}, err
		}
	}
	tid := t.ID
	latestID, err := q.GetLatestTaskEventID(ctx, &tid)
	if err != nil {
		return TaskView{}, err
	}
	view.LastEventID = latestID
	views := []TaskView{view}
	if err := enrichTaskViewsActors(ctx, q, views); err != nil {
		return TaskView{}, err
	}
	return views[0], nil
}

func (s *Service) versionConflictErr(ctx context.Context, q *sqlcgen.Queries, current sqlcgen.Task, expected int64) error {
	blocked, err := q.IsTaskBlocked(ctx, current.ID)
	if err != nil {
		blocked = false
	}
	view, vErr := buildEnrichedSingleTaskView(ctx, q, current, blocked)
	if vErr != nil {
		view = taskToView(current, blocked)
	}
	return &ErrVersionConflict{
		Expected: expected,
		Actual:   current.Version,
		Current:  &view,
	}
}

func isTerminalStatus(status string) bool {
	return status == "done" || status == "cancelled"
}

func isNonTerminalStatus(status string) bool {
	return status != "done" && status != "cancelled"
}

func notifyUnblockedDependents(ctx context.Context, q *sqlcgen.Queries, blocker sqlcgen.Task, actorID string, now int64) ([]string, error) {
	dependents, err := q.ListTaskDependents(ctx, blocker.ID)
	if err != nil {
		return nil, err
	}
	var unblockedIDs []string
	for _, dep := range dependents {
		if dep.DeletedAt != nil || isTerminalStatus(dep.Status) {
			continue
		}
		blocked, err := q.IsTaskBlocked(ctx, dep.ID)
		if err != nil {
			return nil, err
		}
		if !blocked {
			if err := appendTaskEvent(ctx, q, dep.ID, actorID, "task.unblocked", "activity", map[string]any{
				"unblocked_by_task_id": blocker.ID,
				"unblocked_by_number":  blocker.Number,
			}, now); err != nil {
				return nil, err
			}
			unblockedIDs = append(unblockedIDs, dep.ID)
		}
	}
	return unblockedIDs, nil
}

func (s *Service) checkIdempotencyRead(ctx context.Context, actorID string, idem *IdempotencyInput) (*IdempotencyReplay, error) {
	if idem == nil || idem.Key == "" {
		return nil, nil
	}
	return checkIdempotencyTx(ctx, s.store.ReadQueries(), actorID, idem)
}

func checkIdempotencyTx(ctx context.Context, q *sqlcgen.Queries, actorID string, idem *IdempotencyInput) (*IdempotencyReplay, error) {
	if idem == nil || idem.Key == "" {
		return nil, nil
	}
	existing, err := q.GetIdempotencyKey(ctx, sqlcgen.GetIdempotencyKeyParams{
		ActorID: actorID,
		Key:     idem.Key,
	})
	if err == nil {
		if existing.RequestHash != idem.RequestHash || existing.Method != idem.Method || existing.Path != idem.Path {
			return nil, ErrIdempotencyMismatch
		}
		return &IdempotencyReplay{
			Status: int(existing.ResponseStatus),
			Body:   []byte(existing.ResponseBody),
		}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return nil, nil
}

func saveIdempotencyTx(ctx context.Context, q *sqlcgen.Queries, actorID string, idem *IdempotencyInput, status int, bodyObj any, now int64) error {
	if idem == nil || idem.Key == "" {
		return nil
	}
	bodyBytes, err := json.Marshal(bodyObj)
	if err != nil {
		return err
	}
	_, err = q.InsertIdempotencyKey(ctx, sqlcgen.InsertIdempotencyKeyParams{
		ActorID:        actorID,
		Key:            idem.Key,
		Method:         idem.Method,
		Path:           idem.Path,
		RequestHash:    idem.RequestHash,
		ResponseStatus: int64(status),
		ResponseBody:   string(bodyBytes),
		CreatedAt:      now,
	})
	return err
}

func appendTaskEvent(ctx context.Context, q *sqlcgen.Queries, taskID, actorID, eventType, category string, payload any, createdAt int64) error {
	_, err := appendTaskEventRet(ctx, q, taskID, actorID, eventType, category, payload, createdAt)
	return err
}

func appendTaskEventRet(ctx context.Context, q *sqlcgen.Queries, taskID, actorID, eventType, category string, payload any, createdAt int64) (sqlcgen.Event, error) {
	payloadJSON := "{}"
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return sqlcgen.Event{}, err
		}
		payloadJSON = string(b)
	}
	return q.AppendEvent(ctx, sqlcgen.AppendEventParams{
		Type:          eventType,
		EntityType:    "task",
		EntityID:      taskID,
		TaskID:        &taskID,
		ActorID:       actorID,
		Category:      category,
		Payload:       payloadJSON,
		CreatedAt:     createdAt,
		ParentEventID: nil,
	})
}

func optStrEqual(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func optInt64Equal(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}
