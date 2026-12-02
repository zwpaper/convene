package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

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
	store   *store.Store
	svc     *service.Service
	handler http.Handler
}

// NewServer constructs an HTTP API server with healthz unauthenticated and /api/v1/
// routes protected by identity.Middleware.
func NewServer(s *store.Store, svc *service.Service, idCfg identity.Config) *Server {
	return NewServerWithUI(s, svc, idCfg, nil)
}

// NewServerWithUI constructs an HTTP API server and optionally mounts uiHandler at "/"
// while keeping /healthz and /api/ precedence.
func NewServerWithUI(s *store.Store, svc *service.Service, idCfg identity.Config, uiHandler http.Handler) *Server {
	srv := &Server{
		store: s,
		svc:   svc,
	}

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
	rootMux.Handle("/api/", csrfSameOriginMiddleware(identity.Middleware(s, idCfg)(captureActorMiddleware(apiMux))))
	if uiHandler != nil {
		rootMux.Handle("/", uiHandler)
	}

	srv.handler = requestIDMiddleware(accessLogMiddleware(rootMux))
	return srv
}

func csrfSameOriginMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			vals := r.Header.Values("Sec-Fetch-Site")
			if len(vals) > 1 {
				writeProblem(w, r, Problem{
					Title:  "Forbidden",
					Status: http.StatusForbidden,
					Detail: "cross-site mutating requests are not allowed",
					Code:   "cross_site_request",
				})
				return
			}
			if len(vals) == 1 {
				site := strings.TrimSpace(vals[0])
				if site != "" && !strings.EqualFold(site, "same-origin") && !strings.EqualFold(site, "none") {
					writeProblem(w, r, Problem{
						Title:  "Forbidden",
						Status: http.StatusForbidden,
						Detail: "cross-site mutating requests are not allowed",
						Code:   "cross_site_request",
					})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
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
	mux.HandleFunc("DELETE /api/v1/projects/{id}", s.handleDeleteProject)

	// Labels
	mux.HandleFunc("POST /api/v1/labels", s.handleCreateLabel)
	mux.HandleFunc("POST /api/v1/labels/query", s.handleQueryLabels)
	mux.HandleFunc("PATCH /api/v1/labels/{id}", s.handlePatchLabel)
	mux.HandleFunc("DELETE /api/v1/labels/{id}", s.handleDeleteLabel)

	// Tasks
	mux.HandleFunc("POST /api/v1/tasks", s.handleCreateTask)
	mux.HandleFunc("POST /api/v1/tasks/query", s.handleQueryTasks)
	mux.HandleFunc("POST /api/v1/tasks/bulk/create", s.handleBulkCreateTasks)
	mux.HandleFunc("POST /api/v1/tasks/bulk/patch", s.handleBulkPatchTasks)
	mux.HandleFunc("POST /api/v1/tasks/bulk/complete", s.handleBulkCompleteTasks)
	mux.HandleFunc("GET /api/v1/tasks/{ref}", s.handleGetTask)
	mux.HandleFunc("PATCH /api/v1/tasks/{ref}", s.handlePatchTask)
	mux.HandleFunc("DELETE /api/v1/tasks/{ref}", s.handleDeleteTask)

	// Task Actions
	mux.HandleFunc("POST /api/v1/tasks/{ref}/restore", s.handleRestoreTask)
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
	mux.HandleFunc("PATCH /api/v1/tasks/{ref}/comments/{event_id}", s.handlePatchComment)
	mux.HandleFunc("DELETE /api/v1/tasks/{ref}/comments/{event_id}", s.handleDeleteComment)
	mux.HandleFunc("POST /api/v1/tasks/{ref}/events/query", s.handleQueryTaskEvents)
	mux.HandleFunc("POST /api/v1/tasks/{ref}/wait", s.handleWaitTaskEvents)

	// External Refs
	mux.HandleFunc("POST /api/v1/external-refs", s.handleUpsertExternalRef)
	mux.HandleFunc("POST /api/v1/external-refs/query", s.handleQueryExternalRefs)
	mux.HandleFunc("POST /api/v1/external-refs/lookup", s.handleLookupExternalRef)
	mux.HandleFunc("DELETE /api/v1/external-refs", s.handleDeleteExternalRef)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if s.store == nil || s.store.Ping(ctx) != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type accessLogMeta struct {
	actorID string
}

type accessLogMetaKey struct{}

type statusResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusResponseWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.status = http.StatusOK
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func captureActorMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if caller, ok := identity.FromContext(r.Context()); ok {
			if meta, mOk := r.Context().Value(accessLogMetaKey{}).(*accessLogMeta); mOk && meta != nil {
				meta.actorID = caller.Actor.ID
			}
		}
		next.ServeHTTP(w, r)
	})
}

func accessLogMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		meta := &accessLogMeta{}
		ctx := context.WithValue(r.Context(), accessLogMetaKey{}, meta)
		sw := &statusResponseWriter{
			ResponseWriter: w,
			status:         http.StatusOK,
		}

		next.ServeHTTP(sw, r.WithContext(ctx))

		durationMs := time.Since(start).Milliseconds()
		attrs := []slog.Attr{
			slog.String("request_id", requestIDFromContext(ctx)),
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", sw.status),
			slog.Int64("duration_ms", durationMs),
		}
		if meta.actorID != "" {
			attrs = append(attrs, slog.String("actor_id", meta.actorID))
		}
		slog.Default().LogAttrs(ctx, slog.LevelInfo, "http_request", attrs...)
	})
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
