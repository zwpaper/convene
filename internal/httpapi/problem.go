package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/zwpaper/convene/internal/service"
)

const problemBaseURI = "https://convene.invalid/problems/"

// Problem represents an RFC 9457 application/problem+json response.
type Problem struct {
	Type      string            `json:"type"`
	Title     string            `json:"title"`
	Status    int               `json:"status"`
	Detail    string            `json:"detail,omitempty"`
	Instance  string            `json:"instance,omitempty"`
	Code      string            `json:"code"`
	Hint      string            `json:"hint,omitempty"`
	RequestID string            `json:"request_id,omitempty"`
	Details   map[string]any    `json:"details,omitempty"`
	Current   *service.TaskView `json:"current,omitempty"`
}

func writeProblem(w http.ResponseWriter, r *http.Request, p Problem) {
	if p.Type == "" {
		p.Type = problemBaseURI + p.Code
	}
	if p.Instance == "" && r != nil && r.URL != nil {
		p.Instance = r.URL.RequestURI()
	}
	if p.RequestID == "" && r != nil {
		p.RequestID = requestIDFromContext(r.Context())
	}

	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}

func writeServiceError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, service.ErrShuttingDown) {
		w.Header().Set("Retry-After", "2")
		writeProblem(w, r, Problem{
			Title:  "Service Unavailable",
			Status: http.StatusServiceUnavailable,
			Detail: "server is shutting down",
			Code:   "shutting_down",
			Hint:   "Server is shutting down; retry POST /api/v1/tasks/{ref}/wait from your last seen after event ID with backoff.",
		})
		return
	}

	if errors.Is(err, service.ErrTooManyWaiters) {
		w.Header().Set("Retry-After", "2")
		writeProblem(w, r, Problem{
			Title:  "Service Unavailable",
			Status: http.StatusServiceUnavailable,
			Detail: "too many concurrent wait requests",
			Code:   "too_many_waiters",
			Hint:   "Too many concurrent wait requests; retry POST /api/v1/tasks/{ref}/wait from your last seen after event ID with backoff.",
		})
		return
	}

	if errors.Is(err, context.Canceled) {
		return
	}

	var vc *service.ErrVersionConflict
	if errors.As(err, &vc) {
		writeProblem(w, r, Problem{
			Title:   "Version Conflict",
			Status:  http.StatusPreconditionFailed,
			Detail:  vc.Error(),
			Code:    "version_conflict",
			Hint:    fmt.Sprintf("Inspect current, merge changes, and retry with If-Match: \"v%d\"", vc.Actual),
			Current: vc.Current,
		})
		return
	}

	if errors.Is(err, service.ErrPreconditionRequired) {
		writeProblem(w, r, Problem{
			Title:  "Precondition Required",
			Status: http.StatusPreconditionRequired,
			Detail: "If-Match header is required for this operation",
			Code:   "precondition_required",
			Hint:   "Include If-Match: \"v<version>\" from the latest GET/mutation response",
		})
		return
	}

	if errors.Is(err, service.ErrDependencyCycle) {
		writeProblem(w, r, Problem{
			Title:  "Dependency Cycle Detected",
			Status: http.StatusUnprocessableEntity,
			Detail: err.Error(),
			Code:   "dependency_cycle",
			Hint:   "Remove the circular dependency edge before retrying",
		})
		return
	}

	if errors.Is(err, service.ErrHierarchyCycle) {
		writeProblem(w, r, Problem{
			Title:  "Hierarchy Cycle Detected",
			Status: http.StatusUnprocessableEntity,
			Detail: err.Error(),
			Code:   "hierarchy_cycle",
			Hint:   "Choose a parent task that is not the task itself or one of its descendants",
		})
		return
	}

	if errors.Is(err, service.ErrIdempotencyMismatch) {
		writeProblem(w, r, Problem{
			Title:  "Idempotency Key Conflict",
			Status: http.StatusUnprocessableEntity,
			Detail: err.Error(),
			Code:   "idempotency_key_mismatch",
			Hint:   "Use a new Idempotency-Key for a different request payload",
		})
		return
	}

	if errors.Is(err, service.ErrConflict) {
		writeProblem(w, r, Problem{
			Title:  "Conflict",
			Status: http.StatusConflict,
			Detail: err.Error(),
			Code:   "conflict",
		})
		return
	}

	if errors.Is(err, service.ErrNotFound) {
		writeProblem(w, r, Problem{
			Title:  "Not Found",
			Status: http.StatusNotFound,
			Detail: err.Error(),
			Code:   "not_found",
		})
		return
	}

	var ve *service.ValidationError
	if errors.As(err, &ve) {
		writeProblem(w, r, Problem{
			Title:   "Bad Request",
			Status:  http.StatusBadRequest,
			Detail:  ve.Message,
			Code:    "validation_error",
			Details: ve.Details,
		})
		return
	}

	if errors.Is(err, service.ErrValidation) {
		writeProblem(w, r, Problem{
			Title:  "Bad Request",
			Status: http.StatusBadRequest,
			Detail: err.Error(),
			Code:   "validation_error",
		})
		return
	}

	writeProblem(w, r, Problem{
		Title:  "Internal Server Error",
		Status: http.StatusInternalServerError,
		Detail: "an unexpected internal error occurred",
		Code:   "internal_error",
	})
}
