package httpapi

import (
	"net/http"

	"github.com/zwpaper/convene/internal/service"
)

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	var req service.CreateProjectInput
	if !decodeJSON(w, r, &req, false) {
		return
	}
	proj, err := s.svc.CreateProject(r.Context(), caller, req)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, proj)
}

func (s *Server) handleQueryProjects(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	var req struct {
		IncludeArchived bool `json:"include_archived"`
	}
	if !decodeJSON(w, r, &req, true) {
		return
	}
	projects, err := s.svc.ListProjects(r.Context(), req.IncludeArchived)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"projects": projects,
	})
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	proj, err := s.svc.GetProject(r.Context(), r.PathValue("id"))
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, proj)
}

func (s *Server) handlePatchProject(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	var req service.UpdateProjectInput
	if !decodeJSON(w, r, &req, false) {
		return
	}
	proj, err := s.svc.UpdateProject(r.Context(), caller, r.PathValue("id"), req)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, proj)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	if err := s.svc.DeleteProject(r.Context(), caller, r.PathValue("id")); err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCreateLabel(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	var req struct {
		Name  string  `json:"name"`
		Color *string `json:"color"`
	}
	if !decodeJSON(w, r, &req, false) {
		return
	}
	lbl, err := s.svc.CreateLabel(r.Context(), req.Name, req.Color)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, lbl)
}

func (s *Server) handleQueryLabels(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	// Accept optional JSON body for query symmetry.
	var req map[string]any
	if !decodeJSON(w, r, &req, true) {
		return
	}
	labels, err := s.svc.ListLabels(r.Context())
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"labels": labels,
	})
}

func (s *Server) handlePatchLabel(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	var req service.UpdateLabelInput
	if !decodeJSON(w, r, &req, false) {
		return
	}
	lbl, err := s.svc.UpdateLabel(r.Context(), r.PathValue("id"), req)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, lbl)
}

func (s *Server) handleDeleteLabel(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	if err := s.svc.DeleteLabel(r.Context(), r.PathValue("id")); err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
