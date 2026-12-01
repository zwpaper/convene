package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/zwpaper/convene/internal/service"
)

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	body, ok := readBodyBytes(w, r)
	if !ok {
		return
	}
	var req service.CreateTaskInput
	if !decodeJSONBytes(w, r, body, &req, false) {
		return
	}

	idem := buildIdempotencyInput(r, body)
	res, err := s.svc.CreateTask(r.Context(), caller, req, idem)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	if res.Replayed != nil {
		writeIdempotencyReplay(w, res.Replayed)
		return
	}

	w.Header().Set("ETag", formatETag(res.Task.Version))
	writeJSON(w, http.StatusCreated, res.Task)
}

func (s *Server) handleQueryTasks(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	var req service.TaskQueryInput
	if !decodeJSON(w, r, &req, true) {
		return
	}
	res, err := s.svc.QueryTasks(r.Context(), caller, req)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	var includes []string
	for _, raw := range r.URL.Query()["include"] {
		for _, part := range strings.Split(raw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				includes = append(includes, p)
			}
		}
	}

	task, err := s.svc.GetTask(r.Context(), r.PathValue("ref"), includes...)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}

	w.Header().Set("ETag", formatETag(task.Version))
	if matchesIfNoneMatch(r.Header.Get("If-None-Match"), task.Version) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handlePatchTask(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	expectedVer, err := parseIfMatch(r)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	var req service.PatchTaskInput
	if !decodeJSON(w, r, &req, false) {
		return
	}
	task, err := s.svc.PatchTask(r.Context(), caller, r.PathValue("ref"), expectedVer, req)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.Header().Set("ETag", formatETag(task.Version))
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	expectedVer, err := parseIfMatch(r)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	task, err := s.svc.DeleteTask(r.Context(), caller, r.PathValue("ref"), expectedVer)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.Header().Set("ETag", formatETag(task.Version))
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleRestoreTask(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	expectedVer, err := parseIfMatch(r)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	var req map[string]any
	if !decodeJSON(w, r, &req, true) {
		return
	}
	task, err := s.svc.RestoreTask(r.Context(), caller, r.PathValue("ref"), expectedVer)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.Header().Set("ETag", formatETag(task.Version))
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleCompleteTask(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	expectedVer, err := parseIfMatch(r)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	var req map[string]any
	if !decodeJSON(w, r, &req, true) {
		return
	}
	task, err := s.svc.CompleteTask(r.Context(), caller, r.PathValue("ref"), expectedVer)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.Header().Set("ETag", formatETag(task.Version))
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleReopenTask(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	expectedVer, err := parseIfMatch(r)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if !decodeJSON(w, r, &req, true) {
		return
	}
	task, err := s.svc.ReopenTask(r.Context(), caller, r.PathValue("ref"), expectedVer, req.Status)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.Header().Set("ETag", formatETag(task.Version))
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleAssignTask(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	expectedVer, err := parseIfMatch(r)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	var req struct {
		AssigneeID string `json:"assignee_id"`
		Me         bool   `json:"me"`
	}
	if !decodeJSON(w, r, &req, false) {
		return
	}
	assigneeID := strings.TrimSpace(req.AssigneeID)
	if assigneeID == "" && req.Me {
		assigneeID = caller.Actor.ID
	}
	task, err := s.svc.AssignTask(r.Context(), caller, r.PathValue("ref"), expectedVer, assigneeID)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.Header().Set("ETag", formatETag(task.Version))
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleUnassignTask(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	expectedVer, err := parseIfMatch(r)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	var req map[string]any
	if !decodeJSON(w, r, &req, true) {
		return
	}
	task, err := s.svc.UnassignTask(r.Context(), caller, r.PathValue("ref"), expectedVer)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.Header().Set("ETag", formatETag(task.Version))
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleMoveTask(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	expectedVer, err := parseIfMatch(r)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	var req service.MoveTaskInput
	if !decodeJSON(w, r, &req, false) {
		return
	}
	task, err := s.svc.MoveTask(r.Context(), caller, r.PathValue("ref"), expectedVer, req)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.Header().Set("ETag", formatETag(task.Version))
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleAddTaskLabels(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	body, ok := readBodyBytes(w, r)
	if !ok {
		return
	}
	var req struct {
		Labels []string `json:"labels"`
	}
	if !decodeJSONBytes(w, r, body, &req, false) {
		return
	}
	idem := buildIdempotencyInput(r, body)
	res, err := s.svc.AddTaskLabels(r.Context(), caller, r.PathValue("ref"), req.Labels, idem)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	if res.Replayed != nil {
		writeIdempotencyReplay(w, res.Replayed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"labels": res.Labels,
	})
}

func (s *Server) handleRemoveTaskLabel(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	if err := s.svc.RemoveTaskLabel(r.Context(), caller, r.PathValue("ref"), r.PathValue("label")); err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListDependencies(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	deps, err := s.svc.ListDependencies(r.Context(), r.PathValue("ref"))
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, deps)
}

func (s *Server) handleAddDependency(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	body, ok := readBodyBytes(w, r)
	if !ok {
		return
	}
	var req struct {
		DependsOn       string `json:"depends_on"`
		DependsOnTaskID string `json:"depends_on_task_id"`
	}
	if !decodeJSONBytes(w, r, body, &req, false) {
		return
	}
	depRef := strings.TrimSpace(req.DependsOn)
	if depRef == "" {
		depRef = strings.TrimSpace(req.DependsOnTaskID)
	}
	if depRef == "" {
		writeServiceError(w, r, &service.ValidationError{Message: "depends_on is required"})
		return
	}
	idem := buildIdempotencyInput(r, body)
	res, err := s.svc.AddDependency(r.Context(), caller, r.PathValue("ref"), depRef, idem)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	if res.Replayed != nil {
		writeIdempotencyReplay(w, res.Replayed)
		return
	}
	writeJSON(w, http.StatusCreated, res.Dependencies)
}

func (s *Server) handleRemoveDependency(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	if err := s.svc.RemoveDependency(r.Context(), caller, r.PathValue("ref"), r.PathValue("other")); err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAddComment(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	body, ok := readBodyBytes(w, r)
	if !ok {
		return
	}
	var req struct {
		Body          string `json:"body"`
		ParentEventID *int64 `json:"parent_event_id"`
	}
	if !decodeJSONBytes(w, r, body, &req, false) {
		return
	}
	idem := buildIdempotencyInput(r, body)
	res, err := s.svc.AddComment(r.Context(), caller, r.PathValue("ref"), req.Body, req.ParentEventID, idem)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	if res.Replayed != nil {
		writeIdempotencyReplay(w, res.Replayed)
		return
	}
	writeJSON(w, http.StatusCreated, res.Event)
}

func (s *Server) handlePatchComment(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	eventID, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("event_id")), 10, 64)
	if err != nil || eventID <= 0 {
		writeServiceError(w, r, &service.ValidationError{Message: "invalid comment event_id"})
		return
	}
	var req struct {
		Body string `json:"body"`
	}
	if !decodeJSON(w, r, &req, false) {
		return
	}
	ev, err := s.svc.UpdateComment(r.Context(), caller, r.PathValue("ref"), eventID, req.Body)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ev)
}

func (s *Server) handleDeleteComment(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	eventID, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("event_id")), 10, 64)
	if err != nil || eventID <= 0 {
		writeServiceError(w, r, &service.ValidationError{Message: "invalid comment event_id"})
		return
	}
	if err := s.svc.DeleteComment(r.Context(), caller, r.PathValue("ref"), eventID); err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleBulkCreateTasks(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	body, ok := readBodyBytes(w, r)
	if !ok {
		return
	}
	var req struct {
		Tasks []service.CreateTaskInput `json:"tasks"`
	}
	if !decodeJSONBytes(w, r, body, &req, false) {
		return
	}
	idem := buildIdempotencyInput(r, body)
	res, err := s.svc.BulkCreateTasks(r.Context(), caller, req.Tasks, idem)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	if res.Replayed != nil {
		writeIdempotencyReplay(w, res.Replayed)
		return
	}
	writeJSON(w, http.StatusOK, res.Response)
}

func (s *Server) handleBulkPatchTasks(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	var req struct {
		Items []service.BulkPatchItem `json:"items"`
	}
	if !decodeJSON(w, r, &req, false) {
		return
	}
	res, err := s.svc.BulkPatchTasks(r.Context(), caller, req.Items)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleBulkCompleteTasks(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	var req struct {
		Items []service.BulkCompleteItem `json:"items"`
	}
	if !decodeJSON(w, r, &req, false) {
		return
	}
	res, err := s.svc.BulkCompleteTasks(r.Context(), caller, req.Items)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleQueryTaskEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	var req struct {
		After    int64  `json:"after"`
		Category string `json:"category"`
		Limit    int    `json:"limit"`
	}
	if !decodeJSON(w, r, &req, true) {
		return
	}
	events, err := s.svc.QueryTaskEvents(r.Context(), r.PathValue("ref"), req.After, req.Category, req.Limit)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events": events,
	})
}

func (s *Server) handleWaitTaskEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	var req struct {
		After     int64  `json:"after"`
		TimeoutMS *int64 `json:"timeout_ms"`
	}
	if !decodeJSON(w, r, &req, true) {
		return
	}
	res, err := s.svc.WaitForTaskEvents(r.Context(), r.PathValue("ref"), req.After, req.TimeoutMS)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
