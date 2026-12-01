package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/service"
	"github.com/zwpaper/convene/internal/store"
)

const maxRequestBodyBytes = 2 << 20 // 2 MiB

type requestIDKey struct{}

func requestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// Server exposes the Convene HTTP API.
type Server struct {
	svc     *service.Service
	handler http.Handler
}

// NewServer constructs an HTTP API server with healthz unauthenticated and /api/v1/
// routes protected by identity.Middleware.
func NewServer(s *store.Store, svc *service.Service, idCfg identity.Config) *Server {
	srv := &Server{svc: svc}

	if idCfg.ErrorHandler == nil {
		idCfg.ErrorHandler = func(w http.ResponseWriter, r *http.Request, status int, code, title, detail string) {
			writeProblem(w, r, Problem{
				Title:  title,
				Status: status,
				Detail: detail,
				Code:   code,
			})
		}
	}

	apiMux := http.NewServeMux()
	srv.registerAPIRoutes(apiMux)

	rootMux := http.NewServeMux()
	rootMux.HandleFunc("GET /healthz", srv.handleHealthz)
	rootMux.Handle("/api/", identity.Middleware(s, idCfg)(apiMux))

	srv.handler = requestIDMiddleware(rootMux)
	return srv
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func (s *Server) registerAPIRoutes(mux *http.ServeMux) {
	// Identity & Actors
	mux.HandleFunc("GET /api/v1/me", s.handleMe)
	mux.HandleFunc("GET /api/v1/actors", s.handleListActors)

	// Projects
	mux.HandleFunc("POST /api/v1/projects", s.handleCreateProject)
	mux.HandleFunc("POST /api/v1/projects/query", s.handleQueryProjects)
	mux.HandleFunc("GET /api/v1/projects/{id}", s.handleGetProject)
	mux.HandleFunc("PATCH /api/v1/projects/{id}", s.handlePatchProject)

	// Labels
	mux.HandleFunc("POST /api/v1/labels", s.handleCreateLabel)
	mux.HandleFunc("POST /api/v1/labels/query", s.handleQueryLabels)

	// Tasks
	mux.HandleFunc("POST /api/v1/tasks", s.handleCreateTask)
	mux.HandleFunc("POST /api/v1/tasks/query", s.handleQueryTasks)
	mux.HandleFunc("GET /api/v1/tasks/{ref}", s.handleGetTask)
	mux.HandleFunc("PATCH /api/v1/tasks/{ref}", s.handlePatchTask)
	mux.HandleFunc("DELETE /api/v1/tasks/{ref}", s.handleDeleteTask)

	// Task Actions
	mux.HandleFunc("POST /api/v1/tasks/{ref}/complete", s.handleCompleteTask)
	mux.HandleFunc("POST /api/v1/tasks/{ref}/reopen", s.handleReopenTask)
	mux.HandleFunc("POST /api/v1/tasks/{ref}/assign", s.handleAssignTask)
	mux.HandleFunc("POST /api/v1/tasks/{ref}/unassign", s.handleUnassignTask)
	mux.HandleFunc("POST /api/v1/tasks/{ref}/move", s.handleMoveTask)

	// Task Labels
	mux.HandleFunc("POST /api/v1/tasks/{ref}/labels", s.handleAddTaskLabels)
	mux.HandleFunc("DELETE /api/v1/tasks/{ref}/labels/{label}", s.handleRemoveTaskLabel)

	// Task Dependencies
	mux.HandleFunc("GET /api/v1/tasks/{ref}/dependencies", s.handleListDependencies)
	mux.HandleFunc("POST /api/v1/tasks/{ref}/dependencies", s.handleAddDependency)
	mux.HandleFunc("DELETE /api/v1/tasks/{ref}/dependencies/{other}", s.handleRemoveDependency)

	// Comments, Events & Long-Poll Wait
	mux.HandleFunc("POST /api/v1/tasks/{ref}/comments", s.handleAddComment)
	mux.HandleFunc("POST /api/v1/tasks/{ref}/events/query", s.handleQueryTaskEvents)
	mux.HandleFunc("POST /api/v1/tasks/{ref}/wait", s.handleWaitTaskEvents)

	// External Refs
	mux.HandleFunc("POST /api/v1/external-refs", s.handleUpsertExternalRef)
	mux.HandleFunc("POST /api/v1/external-refs/lookup", s.handleLookupExternalRef)
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if reqID == "" || len(reqID) > 128 {
			if id, err := store.NewUUIDv7(); err == nil {
				reqID = id
			}
		}
		if reqID != "" {
			w.Header().Set("X-Request-Id", reqID)
		}
		ctx := context.WithValue(r.Context(), requestIDKey{}, reqID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func requireCaller(w http.ResponseWriter, r *http.Request) (identity.Caller, bool) {
	caller, ok := identity.FromContext(r.Context())
	if !ok {
		writeProblem(w, r, Problem{
			Title:  "Unauthorized",
			Status: http.StatusUnauthorized,
			Detail: "missing authenticated caller context",
			Code:   "unauthorized",
		})
		return identity.Caller{}, false
	}
	return caller, true
}

func readBodyBytes(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}
	limited := http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	body, err := io.ReadAll(limited)
	if err != nil {
		writeProblem(w, r, Problem{
			Title:  "Bad Request",
			Status: http.StatusBadRequest,
			Detail: "failed to read request body",
			Code:   "invalid_body",
		})
		return nil, false
	}
	return body, true
}

func decodeJSONBytes(w http.ResponseWriter, r *http.Request, body []byte, dst any, allowEmpty bool) bool {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		if allowEmpty {
			return true
		}
		writeProblem(w, r, Problem{
			Title:  "Bad Request",
			Status: http.StatusBadRequest,
			Detail: "JSON request body is required",
			Code:   "invalid_json",
		})
		return false
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		var synErr *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		detail := "malformed JSON request body"
		if errors.As(err, &synErr) || errors.As(err, &typeErr) {
			detail = err.Error()
		}
		writeProblem(w, r, Problem{
			Title:  "Bad Request",
			Status: http.StatusBadRequest,
			Detail: detail,
			Code:   "invalid_json",
		})
		return false
	}
	return true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) bool {
	body, ok := readBodyBytes(w, r)
	if !ok {
		return false
	}
	return decodeJSONBytes(w, r, body, dst, allowEmpty)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
