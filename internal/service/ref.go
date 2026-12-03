package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/zwpaper/convene/internal/broker"
	"github.com/zwpaper/convene/internal/store"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

// Service implements domain logic over the Store and Broker.
type Service struct {
	store      *store.Store
	broker     *broker.Broker
	shutdownCh <-chan struct{}
	waitSem    chan struct{}
}

// New creates a new Service.
func New(s *store.Store, b *broker.Broker) *Service {
	return &Service{
		store:   s,
		broker:  b,
		waitSem: make(chan struct{}, maxConcurrentWaiters),
	}
}

// NewWithShutdown creates a new Service that cancels /wait requests with ErrShuttingDown
// when shutdownCh is closed.
func NewWithShutdown(s *store.Store, b *broker.Broker, shutdownCh <-chan struct{}) *Service {
	return &Service{
		store:      s,
		broker:     b,
		shutdownCh: shutdownCh,
		waitSem:    make(chan struct{}, maxConcurrentWaiters),
	}
}

// SetShutdownChannel sets a channel whose closure signals graceful server shutdown.
func (s *Service) SetShutdownChannel(ch <-chan struct{}) {
	s.shutdownCh = ch
}

func (s *Service) isShuttingDown() bool {
	if s.shutdownCh == nil {
		return false
	}
	select {
	case <-s.shutdownCh:
		return true
	default:
		return false
	}
}

// ListActors returns all registered actors.
func (s *Service) ListActors(ctx context.Context) ([]sqlcgen.Actor, error) {
	return s.store.ListActors(ctx)
}

// ActorSummary is an inline actor representation enriched with parent principal metadata.
type ActorSummary struct {
	ID          string  `json:"id"`
	PrincipalID string  `json:"principal_id"`
	Kind        string  `json:"kind"`
	Handle      string  `json:"handle"`
	DisplayName string  `json:"display_name"`
	Profile     *string `json:"profile"`
	Via         *string `json:"via"`
	AvatarURL   *string `json:"avatar_url"`
}

func actorDetailToSummary(d sqlcgen.ListActorDetailsByIDsRow) ActorSummary {
	var via *string
	if d.Profile != nil {
		h := d.PrincipalHandle
		via = &h
	}
	return ActorSummary{
		ID:          d.ID,
		PrincipalID: d.PrincipalID,
		Kind:        d.PrincipalKind,
		Handle:      d.Handle,
		DisplayName: d.DisplayName,
		Profile:     d.Profile,
		Via:         via,
		AvatarURL:   d.AvatarUrl,
	}
}

// EventView is the API-facing event representation with inline actor summary and thread/edit/delete fields.
type EventView struct {
	ID            int64         `json:"id"`
	Type          string        `json:"type"`
	EntityType    string        `json:"entity_type"`
	EntityID      string        `json:"entity_id"`
	TaskID        *string       `json:"task_id"`
	ActorID       string        `json:"actor_id"`
	Actor         *ActorSummary `json:"actor,omitempty"`
	Category      string        `json:"category"`
	Payload       string        `json:"payload"`
	CreatedAt     int64         `json:"created_at"`
	ParentEventID *int64        `json:"parent_event_id"`
	EditedAt      *int64        `json:"edited_at"`
	DeletedAt     *int64        `json:"deleted_at"`
}

func eventToView(ev sqlcgen.Event, actors map[string]ActorSummary) EventView {
	var actorPtr *ActorSummary
	if a, ok := actors[ev.ActorID]; ok {
		aCopy := a
		actorPtr = &aCopy
	}
	return EventView{
		ID:            ev.ID,
		Type:          ev.Type,
		EntityType:    ev.EntityType,
		EntityID:      ev.EntityID,
		TaskID:        ev.TaskID,
		ActorID:       ev.ActorID,
		Actor:         actorPtr,
		Category:      ev.Category,
		Payload:       ev.Payload,
		CreatedAt:     ev.CreatedAt,
		ParentEventID: ev.ParentEventID,
		EditedAt:      ev.EditedAt,
		DeletedAt:     ev.DeletedAt,
	}
}

// TaskView is the API-facing task representation enriched with ReadableID, IsBlocked,
// inline ActorSummary fields, LastEventID, and optional included collections.
type TaskView struct {
	ID               string                `json:"id"`
	Number           int64                 `json:"number"`
	ReadableID       string                `json:"readable_id"`
	ProjectID        string                `json:"project_id"`
	ParentTaskID     *string               `json:"parent_task_id"`
	ParentReadableID *string               `json:"parent_readable_id,omitempty"`
	Title            string                `json:"title"`
	Description      string                `json:"description"`
	Status           string                `json:"status"`
	Priority         int64                 `json:"priority"`
	AssigneeID       *string               `json:"assignee_id"`
	DueAt            *int64                `json:"due_at"`
	StartAt          *int64                `json:"start_at"`
	Position         float64               `json:"position"`
	Version          int64                 `json:"version"`
	CreatedBy        string                `json:"created_by"`
	UpdatedBy        string                `json:"updated_by"`
	CreatedAt        int64                 `json:"created_at"`
	UpdatedAt        int64                 `json:"updated_at"`
	CompletedAt      *int64                `json:"completed_at"`
	DeletedAt        *int64                `json:"deleted_at,omitempty"`
	IsBlocked        bool                  `json:"is_blocked"`
	LastEventID      int64                 `json:"last_event_id"`
	CreatedByActor   *ActorSummary         `json:"created_by_actor,omitempty"`
	UpdatedByActor   *ActorSummary         `json:"updated_by_actor,omitempty"`
	AssigneeActor    *ActorSummary         `json:"assignee_actor"`
	Labels           []sqlcgen.Label       `json:"labels,omitzero"`
	Dependencies     []TaskView            `json:"dependencies,omitzero"`
	Dependents       []TaskView            `json:"dependents,omitzero"`
	ExternalRefs     []sqlcgen.ExternalRef `json:"external_refs,omitzero"`
	Subtasks         []TaskView            `json:"subtasks,omitzero"`
}

// MarshalJSON omits optional include slices when nil (not requested), while preserving
// explicitly requested empty slices as [] in the JSON output.
func (v TaskView) MarshalJSON() ([]byte, error) {
	type taskViewAlias TaskView
	type taskViewOut struct {
		taskViewAlias
		Labels       *[]sqlcgen.Label       `json:"labels,omitempty"`
		Dependencies *[]TaskView            `json:"dependencies,omitempty"`
		Dependents   *[]TaskView            `json:"dependents,omitempty"`
		ExternalRefs *[]sqlcgen.ExternalRef `json:"external_refs,omitempty"`
		Subtasks     *[]TaskView            `json:"subtasks,omitempty"`
	}
	out := taskViewOut{
		taskViewAlias: taskViewAlias(v),
	}
	if v.Labels != nil {
		s := v.Labels
		out.Labels = &s
	}
	if v.Dependencies != nil {
		s := v.Dependencies
		out.Dependencies = &s
	}
	if v.Dependents != nil {
		s := v.Dependents
		out.Dependents = &s
	}
	if v.ExternalRefs != nil {
		s := v.ExternalRefs
		out.ExternalRefs = &s
	}
	if v.Subtasks != nil {
		s := v.Subtasks
		out.Subtasks = &s
	}
	return json.Marshal(out)
}

func taskToView(t sqlcgen.Task, isBlocked bool) TaskView {
	return TaskView{
		ID:           t.ID,
		Number:       t.Number,
		ReadableID:   fmt.Sprintf("TASK-%d", t.Number),
		ProjectID:    t.ProjectID,
		ParentTaskID: t.ParentTaskID,
		Title:        t.Title,
		Description:  t.Description,
		Status:       t.Status,
		Priority:     t.Priority,
		AssigneeID:   t.AssigneeID,
		DueAt:        t.DueAt,
		StartAt:      t.StartAt,
		Position:     t.Position,
		Version:      t.Version,
		CreatedBy:    t.CreatedBy,
		UpdatedBy:    t.UpdatedBy,
		CreatedAt:    t.CreatedAt,
		UpdatedAt:    t.UpdatedAt,
		CompletedAt:  t.CompletedAt,
		DeletedAt:    t.DeletedAt,
		IsBlocked:    isBlocked,
	}
}

func loadActorSummaryMap(ctx context.Context, q *sqlcgen.Queries, actorIDs []string) (map[string]ActorSummary, error) {
	details, err := store.GetActorDetailsMap(ctx, q, actorIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]ActorSummary, len(details))
	for id, d := range details {
		out[id] = actorDetailToSummary(d)
	}
	return out, nil
}

func collectTaskActorIDs(views []TaskView, out *[]string) {
	for i := range views {
		v := &views[i]
		*out = append(*out, v.CreatedBy, v.UpdatedBy)
		if v.AssigneeID != nil && *v.AssigneeID != "" {
			*out = append(*out, *v.AssigneeID)
		}
		if len(v.Dependencies) > 0 {
			collectTaskActorIDs(v.Dependencies, out)
		}
		if len(v.Dependents) > 0 {
			collectTaskActorIDs(v.Dependents, out)
		}
		if len(v.Subtasks) > 0 {
			collectTaskActorIDs(v.Subtasks, out)
		}
	}
}

func applyActorsToTaskViews(views []TaskView, actors map[string]ActorSummary) {
	for i := range views {
		v := &views[i]
		if a, ok := actors[v.CreatedBy]; ok {
			aCopy := a
			v.CreatedByActor = &aCopy
		}
		if a, ok := actors[v.UpdatedBy]; ok {
			aCopy := a
			v.UpdatedByActor = &aCopy
		}
		if v.AssigneeID != nil {
			if a, ok := actors[*v.AssigneeID]; ok {
				aCopy := a
				v.AssigneeActor = &aCopy
			}
		}
		if len(v.Dependencies) > 0 {
			applyActorsToTaskViews(v.Dependencies, actors)
		}
		if len(v.Dependents) > 0 {
			applyActorsToTaskViews(v.Dependents, actors)
		}
		if len(v.Subtasks) > 0 {
			applyActorsToTaskViews(v.Subtasks, actors)
		}
	}
}

func enrichTaskViewsActors(ctx context.Context, q *sqlcgen.Queries, views []TaskView) error {
	if len(views) == 0 {
		return nil
	}
	ids := make([]string, 0, len(views)*3)
	collectTaskActorIDs(views, &ids)
	actors, err := loadActorSummaryMap(ctx, q, ids)
	if err != nil {
		return err
	}
	applyActorsToTaskViews(views, actors)
	return nil
}

func collectParentTaskIDs(views []TaskView, out *[]string) {
	for i := range views {
		v := &views[i]
		if v.ParentTaskID != nil && *v.ParentTaskID != "" {
			*out = append(*out, *v.ParentTaskID)
		}
		if len(v.Dependencies) > 0 {
			collectParentTaskIDs(v.Dependencies, out)
		}
		if len(v.Dependents) > 0 {
			collectParentTaskIDs(v.Dependents, out)
		}
		if len(v.Subtasks) > 0 {
			collectParentTaskIDs(v.Subtasks, out)
		}
	}
}

func applyParentReadableIDs(views []TaskView, numbers map[string]int64) {
	for i := range views {
		v := &views[i]
		if v.ParentTaskID != nil && *v.ParentTaskID != "" {
			if num, ok := numbers[*v.ParentTaskID]; ok {
				readable := fmt.Sprintf("TASK-%d", num)
				v.ParentReadableID = &readable
			}
		}
		if len(v.Dependencies) > 0 {
			applyParentReadableIDs(v.Dependencies, numbers)
		}
		if len(v.Dependents) > 0 {
			applyParentReadableIDs(v.Dependents, numbers)
		}
		if len(v.Subtasks) > 0 {
			applyParentReadableIDs(v.Subtasks, numbers)
		}
	}
}

func enrichTaskViewsParentReadableIDs(ctx context.Context, st *store.Store, views []TaskView) error {
	if len(views) == 0 {
		return nil
	}
	var ids []string
	collectParentTaskIDs(views, &ids)
	if len(ids) == 0 {
		return nil
	}
	numbers, err := st.GetTaskNumbersByIDs(ctx, ids)
	if err != nil {
		return err
	}
	applyParentReadableIDs(views, numbers)
	return nil
}

func enrichEventViews(ctx context.Context, q *sqlcgen.Queries, events []sqlcgen.Event) ([]EventView, error) {
	ids := make([]string, 0, len(events))
	for _, ev := range events {
		ids = append(ids, ev.ActorID)
	}
	actors, err := loadActorSummaryMap(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	out := make([]EventView, 0, len(events))
	for _, ev := range events {
		out = append(out, eventToView(ev, actors))
	}
	return out, nil
}

// ParsedTaskRef holds either a task UUID or a positive task number.
type ParsedTaskRef struct {
	ID     string
	Number int64
}

// ParseTaskRef parses a task reference: UUID, "TASK-<n>" (case-insensitive), "#<n>", or "<n>".
func ParseTaskRef(ref string) (ParsedTaskRef, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return ParsedTaskRef{}, validationErr("task reference must not be empty")
	}

	if strings.HasPrefix(trimmed, "#") {
		num, err := parsePositiveDigits(trimmed[1:])
		if err != nil {
			return ParsedTaskRef{}, validationErr(fmt.Sprintf("invalid task reference %q", ref))
		}
		return ParsedTaskRef{Number: num}, nil
	}

	if len(trimmed) > 5 && strings.EqualFold(trimmed[:5], "TASK-") {
		num, err := parsePositiveDigits(trimmed[5:])
		if err != nil {
			return ParsedTaskRef{}, validationErr(fmt.Sprintf("invalid task reference %q", ref))
		}
		return ParsedTaskRef{Number: num}, nil
	}

	if num, err := parsePositiveDigits(trimmed); err == nil {
		return ParsedTaskRef{Number: num}, nil
	}

	parsedUUID, err := uuid.Parse(trimmed)
	if err != nil {
		return ParsedTaskRef{}, validationErr(fmt.Sprintf("invalid task reference %q", ref))
	}
	return ParsedTaskRef{ID: parsedUUID.String()}, nil
}

func parsePositiveDigits(s string) (int64, error) {
	if s == "" {
		return 0, errors.New("empty")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("non-digit")
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("out of range")
	}
	return n, nil
}

func (s *Service) resolveTask(ctx context.Context, q *sqlcgen.Queries, ref string) (sqlcgen.Task, error) {
	parsed, err := ParseTaskRef(ref)
	if err != nil {
		return sqlcgen.Task{}, err
	}

	var task sqlcgen.Task
	if parsed.ID != "" {
		task, err = q.GetTaskByID(ctx, parsed.ID)
	} else {
		task, err = q.GetTaskByNumber(ctx, parsed.Number)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sqlcgen.Task{}, notFoundErr(fmt.Sprintf("task %q not found", ref))
		}
		return sqlcgen.Task{}, err
	}
	return task, nil
}

func (s *Service) resolveTaskIncludeDeleted(ctx context.Context, q *sqlcgen.Queries, ref string) (sqlcgen.Task, error) {
	parsed, err := ParseTaskRef(ref)
	if err != nil {
		return sqlcgen.Task{}, err
	}

	var task sqlcgen.Task
	if parsed.ID != "" {
		task, err = q.GetTaskByIDIncludeDeleted(ctx, parsed.ID)
	} else {
		task, err = q.GetTaskByNumberIncludeDeleted(ctx, parsed.Number)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sqlcgen.Task{}, notFoundErr(fmt.Sprintf("task %q not found", ref))
		}
		return sqlcgen.Task{}, err
	}
	return task, nil
}
