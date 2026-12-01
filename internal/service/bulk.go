package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

const maxBulkItems = 100

// BulkItemError describes a per-item failure in a bulk operation.
type BulkItemError struct {
	Status  int            `json:"status"`
	Code    string         `json:"code"`
	Title   string         `json:"title"`
	Detail  string         `json:"detail"`
	Hint    string         `json:"hint,omitempty"`
	Details map[string]any `json:"details,omitempty"`
	Current *TaskView      `json:"current,omitempty"`
}

// BulkItemResult represents the outcome of a single item in a bulk operation.
type BulkItemResult struct {
	Index  int            `json:"index"`
	OK     bool           `json:"ok"`
	Status int            `json:"status"`
	Task   *TaskView      `json:"task,omitempty"`
	Error  *BulkItemError `json:"error,omitempty"`
}

// BulkTaskResponse is returned by bulk task endpoints.
type BulkTaskResponse struct {
	Results []BulkItemResult `json:"results"`
}

// BulkCreateResult holds the bulk create response or replayed idempotency payload.
type BulkCreateResult struct {
	Response BulkTaskResponse
	Replayed *IdempotencyReplay
}

// BulkPatchItem defines a single patch operation inside POST /api/v1/tasks/bulk/patch.
type BulkPatchItem struct {
	Ref     string `json:"ref"`
	IfMatch string `json:"if_match"`
	PatchTaskInput
}

// BulkCompleteItem defines a single complete operation inside POST /api/v1/tasks/bulk/complete.
type BulkCompleteItem struct {
	Ref     string `json:"ref"`
	IfMatch string `json:"if_match"`
}

// ParseIfMatchValue parses an OCC version string like `"v3"`, `v3`, or `3`.
func ParseIfMatchValue(raw string) (*int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, ErrPreconditionRequired
	}

	tag := strings.TrimPrefix(trimmed, "W/")
	tag = strings.TrimSpace(tag)
	if len(tag) >= 2 && tag[0] == '"' && tag[len(tag)-1] == '"' {
		tag = tag[1 : len(tag)-1]
	}

	if ver, err := strconv.ParseInt(tag, 10, 64); err == nil && ver > 0 {
		return &ver, nil
	}

	if !strings.HasPrefix(tag, "v") && !strings.HasPrefix(tag, "V") {
		return nil, validationErr(fmt.Sprintf("invalid If-Match value %q; expected \"v<version>\"", raw))
	}
	verStr := tag[1:]
	if verStr == "" {
		return nil, validationErr(fmt.Sprintf("invalid If-Match value %q; expected \"v<version>\"", raw))
	}
	ver, err := strconv.ParseInt(verStr, 10, 64)
	if err != nil || ver <= 0 {
		return nil, validationErr(fmt.Sprintf("invalid If-Match version %q", raw))
	}
	return &ver, nil
}

// BulkCreateTasks creates up to 100 tasks independently with optional Idempotency-Key support.
func (s *Service) BulkCreateTasks(ctx context.Context, caller identity.Caller, tasks []CreateTaskInput, idem *IdempotencyInput) (BulkCreateResult, error) {
	if replay, err := s.checkIdempotencyRead(ctx, caller.Actor.ID, idem); err != nil {
		return BulkCreateResult{}, err
	} else if replay != nil {
		return BulkCreateResult{Replayed: replay}, nil
	}

	if len(tasks) == 0 {
		return BulkCreateResult{}, validationErr("tasks array must not be empty")
	}
	if len(tasks) > maxBulkItems {
		return BulkCreateResult{}, validationErr(fmt.Sprintf("maximum %d items allowed per bulk request", maxBulkItems))
	}

	results := make([]BulkItemResult, 0, len(tasks))
	for i, item := range tasks {
		res, err := s.CreateTask(ctx, caller, item, nil)
		if err != nil {
			itemErr := errorToBulkItemError(err)
			results = append(results, BulkItemResult{
				Index:  i,
				OK:     false,
				Status: itemErr.Status,
				Error:  &itemErr,
			})
			continue
		}
		tv := res.Task
		results = append(results, BulkItemResult{
			Index:  i,
			OK:     true,
			Status: http.StatusCreated,
			Task:   &tv,
		})
	}

	resp := BulkTaskResponse{Results: results}
	if idem != nil && idem.Key != "" {
		var replayed *IdempotencyReplay
		now := time.Now().UnixMilli()
		err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
			if r, err := checkIdempotencyTx(ctx, q, caller.Actor.ID, idem); err != nil {
				return err
			} else if r != nil {
				replayed = r
				return nil
			}
			return saveIdempotencyTx(ctx, q, caller.Actor.ID, idem, http.StatusOK, resp, now)
		})
		if err != nil {
			return BulkCreateResult{}, err
		}
		if replayed != nil {
			return BulkCreateResult{Replayed: replayed}, nil
		}
	}

	return BulkCreateResult{Response: resp}, nil
}

// BulkPatchTasks applies up to 100 OCC-protected task patches independently.
func (s *Service) BulkPatchTasks(ctx context.Context, caller identity.Caller, items []BulkPatchItem) (BulkTaskResponse, error) {
	if len(items) == 0 {
		return BulkTaskResponse{}, validationErr("items array must not be empty")
	}
	if len(items) > maxBulkItems {
		return BulkTaskResponse{}, validationErr(fmt.Sprintf("maximum %d items allowed per bulk request", maxBulkItems))
	}

	results := make([]BulkItemResult, 0, len(items))
	for i, item := range items {
		expectedVer, err := ParseIfMatchValue(item.IfMatch)
		if err != nil {
			itemErr := errorToBulkItemError(err)
			results = append(results, BulkItemResult{
				Index:  i,
				OK:     false,
				Status: itemErr.Status,
				Error:  &itemErr,
			})
			continue
		}

		tv, err := s.PatchTask(ctx, caller, item.Ref, expectedVer, item.PatchTaskInput)
		if err != nil {
			itemErr := errorToBulkItemError(err)
			results = append(results, BulkItemResult{
				Index:  i,
				OK:     false,
				Status: itemErr.Status,
				Error:  &itemErr,
			})
			continue
		}
		results = append(results, BulkItemResult{
			Index:  i,
			OK:     true,
			Status: http.StatusOK,
			Task:   &tv,
		})
	}

	return BulkTaskResponse{Results: results}, nil
}

// BulkCompleteTasks completes up to 100 OCC-protected tasks independently and emits unblocked wakeups.
func (s *Service) BulkCompleteTasks(ctx context.Context, caller identity.Caller, items []BulkCompleteItem) (BulkTaskResponse, error) {
	if len(items) == 0 {
		return BulkTaskResponse{}, validationErr("items array must not be empty")
	}
	if len(items) > maxBulkItems {
		return BulkTaskResponse{}, validationErr(fmt.Sprintf("maximum %d items allowed per bulk request", maxBulkItems))
	}

	results := make([]BulkItemResult, 0, len(items))
	for i, item := range items {
		expectedVer, err := ParseIfMatchValue(item.IfMatch)
		if err != nil {
			itemErr := errorToBulkItemError(err)
			results = append(results, BulkItemResult{
				Index:  i,
				OK:     false,
				Status: itemErr.Status,
				Error:  &itemErr,
			})
			continue
		}

		tv, err := s.CompleteTask(ctx, caller, item.Ref, expectedVer)
		if err != nil {
			itemErr := errorToBulkItemError(err)
			results = append(results, BulkItemResult{
				Index:  i,
				OK:     false,
				Status: itemErr.Status,
				Error:  &itemErr,
			})
			continue
		}
		results = append(results, BulkItemResult{
			Index:  i,
			OK:     true,
			Status: http.StatusOK,
			Task:   &tv,
		})
	}

	return BulkTaskResponse{Results: results}, nil
}

func errorToBulkItemError(err error) BulkItemError {
	var vc *ErrVersionConflict
	if errors.As(err, &vc) {
		return BulkItemError{
			Status:  http.StatusPreconditionFailed,
			Code:    "version_conflict",
			Title:   "Version Conflict",
			Detail:  vc.Error(),
			Hint:    fmt.Sprintf("Inspect current, merge changes, and retry with If-Match: \"v%d\"", vc.Actual),
			Current: vc.Current,
		}
	}
	if errors.Is(err, ErrPreconditionRequired) {
		return BulkItemError{
			Status: http.StatusPreconditionRequired,
			Code:   "precondition_required",
			Title:  "Precondition Required",
			Detail: "if_match is required for this operation",
			Hint:   "Include if_match: \"v<version>\" from the latest GET/mutation response",
		}
	}
	if errors.Is(err, ErrDependencyCycle) {
		return BulkItemError{
			Status: http.StatusUnprocessableEntity,
			Code:   "dependency_cycle",
			Title:  "Dependency Cycle Detected",
			Detail: err.Error(),
		}
	}
	if errors.Is(err, ErrHierarchyCycle) {
		return BulkItemError{
			Status: http.StatusUnprocessableEntity,
			Code:   "hierarchy_cycle",
			Title:  "Hierarchy Cycle Detected",
			Detail: err.Error(),
			Hint:   "Choose a parent task that is not the task itself or one of its descendants",
		}
	}
	if errors.Is(err, ErrConflict) {
		return BulkItemError{
			Status: http.StatusConflict,
			Code:   "conflict",
			Title:  "Conflict",
			Detail: err.Error(),
		}
	}
	if errors.Is(err, ErrNotFound) {
		return BulkItemError{
			Status: http.StatusNotFound,
			Code:   "not_found",
			Title:  "Not Found",
			Detail: err.Error(),
		}
	}
	var ve *ValidationError
	if errors.As(err, &ve) {
		return BulkItemError{
			Status:  http.StatusBadRequest,
			Code:    "validation_error",
			Title:   "Bad Request",
			Detail:  ve.Message,
			Details: ve.Details,
		}
	}
	if errors.Is(err, ErrValidation) {
		return BulkItemError{
			Status: http.StatusBadRequest,
			Code:   "validation_error",
			Title:  "Bad Request",
			Detail: err.Error(),
		}
	}
	return BulkItemError{
		Status: http.StatusInternalServerError,
		Code:   "internal_error",
		Title:  "Internal Server Error",
		Detail: "an unexpected internal error occurred",
	}
}
