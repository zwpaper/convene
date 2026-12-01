package service

import (
	"context"
	"database/sql"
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
	store  *store.Store
	broker *broker.Broker
}

// New creates a new Service.
func New(s *store.Store, b *broker.Broker) *Service {
	return &Service{
		store:  s,
		broker: b,
	}
}

// ListActors returns all registered actors.
func (s *Service) ListActors(ctx context.Context) ([]sqlcgen.Actor, error) {
	return s.store.ListActors(ctx)
}

// TaskView is the API-facing task representation enriched with ReadableID, IsBlocked,
// and optional included collections.
type TaskView struct {
	ID           string                `json:"id"`
	Number       int64                 `json:"number"`
	ReadableID   string                `json:"readable_id"`
	ProjectID    string                `json:"project_id"`
	Title        string                `json:"title"`
	Description  string                `json:"description"`
	Status       string                `json:"status"`
	Priority     int64                 `json:"priority"`
	AssigneeID   *string               `json:"assignee_id"`
	DueAt        *int64                `json:"due_at"`
	StartAt      *int64                `json:"start_at"`
	Position     float64               `json:"position"`
	Version      int64                 `json:"version"`
	CreatedBy    string                `json:"created_by"`
	UpdatedBy    string                `json:"updated_by"`
	CreatedAt    int64                 `json:"created_at"`
	UpdatedAt    int64                 `json:"updated_at"`
	CompletedAt  *int64                `json:"completed_at"`
	DeletedAt    *int64                `json:"deleted_at,omitempty"`
	IsBlocked    bool                  `json:"is_blocked"`
	Labels       []sqlcgen.Label       `json:"labels,omitzero"`
	Dependencies []TaskView            `json:"dependencies,omitzero"`
	ExternalRefs []sqlcgen.ExternalRef `json:"external_refs,omitzero"`
}

func taskToView(t sqlcgen.Task, isBlocked bool) TaskView {
	return TaskView{
		ID:          t.ID,
		Number:      t.Number,
		ReadableID:  fmt.Sprintf("TASK-%d", t.Number),
		ProjectID:   t.ProjectID,
		Title:       t.Title,
		Description: t.Description,
		Status:      t.Status,
		Priority:    t.Priority,
		AssigneeID:  t.AssigneeID,
		DueAt:       t.DueAt,
		StartAt:     t.StartAt,
		Position:    t.Position,
		Version:     t.Version,
		CreatedBy:   t.CreatedBy,
		UpdatedBy:   t.UpdatedBy,
		CreatedAt:   t.CreatedAt,
		UpdatedAt:   t.UpdatedAt,
		CompletedAt: t.CompletedAt,
		DeletedAt:   t.DeletedAt,
		IsBlocked:   isBlocked,
	}
}

// ParsedTaskRef holds either a task UUID or a positive task number.
type ParsedTaskRef struct {
	ID     string
	Number int64
}

// ParseTaskRef parses a dual task reference: UUID, "TASK-<n>" (case-insensitive), or "#<n>".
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
