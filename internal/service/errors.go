package service

import (
	"errors"
	"fmt"
	"strings"
)

var (
	ErrNotFound             = errors.New("not found")
	ErrValidation           = errors.New("validation error")
	ErrConflict             = errors.New("conflict")
	ErrDependencyCycle      = errors.New("dependency cycle detected")
	ErrHierarchyCycle       = errors.New("hierarchy cycle detected")
	ErrShuttingDown         = errors.New("server shutting down")
	ErrTooManyWaiters       = errors.New("too many concurrent waiters")
	ErrPreconditionRequired = errors.New("precondition required")
	ErrIdempotencyMismatch  = errors.New("idempotency key payload mismatch")
)

// ErrVersionConflict indicates an optimistic concurrency control (OCC) mismatch.
type ErrVersionConflict struct {
	Expected int64
	Actual   int64
	Current  *TaskView
}

func (e *ErrVersionConflict) Error() string {
	return fmt.Sprintf("version conflict: expected v%d, actual v%d", e.Expected, e.Actual)
}

// ValidationError wraps ErrValidation with a contextual message and optional field details.
type ValidationError struct {
	Message string
	Details map[string]any
}

func (e *ValidationError) Error() string {
	return e.Message
}

func (e *ValidationError) Unwrap() error {
	return ErrValidation
}

func validationErr(msg string) error {
	return &ValidationError{Message: msg}
}

func validationErrDetails(msg string, details map[string]any) error {
	return &ValidationError{Message: msg, Details: details}
}

// NotFoundError wraps ErrNotFound with a contextual message.
type NotFoundError struct {
	Message string
}

func (e *NotFoundError) Error() string {
	return e.Message
}

func (e *NotFoundError) Unwrap() error {
	return ErrNotFound
}

func notFoundErr(msg string) error {
	return &NotFoundError{Message: msg}
}

// ConflictError wraps ErrConflict with a contextual message.
type ConflictError struct {
	Message string
}

func (e *ConflictError) Error() string {
	return e.Message
}

func (e *ConflictError) Unwrap() error {
	return ErrConflict
}

func conflictErr(msg string) error {
	return &ConflictError{Message: msg}
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed")
}
