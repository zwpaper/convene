package httpapi

import (
	"net/http"

	"github.com/zwpaper/convene/internal/service"
)

func (s *Server) handleUpsertExternalRef(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	var req service.UpsertExternalRefInput
	if !decodeJSON(w, r, &req, false) {
		return
	}
	ref, err := s.svc.UpsertExternalRef(r.Context(), caller, req)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ref)
}

func (s *Server) handleLookupExternalRef(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	var req struct {
		Provider   string `json:"provider"`
		ExternalID string `json:"external_id"`
		EntityType string `json:"entity_type"`
	}
	if !decodeJSON(w, r, &req, false) {
		return
	}
	ref, err := s.svc.LookupExternalRef(r.Context(), req.Provider, req.ExternalID, req.EntityType)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ref)
}

func (s *Server) handleQueryExternalRefs(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	var req struct {
		EntityType string `json:"entity_type"`
		EntityID   string `json:"entity_id"`
	}
	if !decodeJSON(w, r, &req, false) {
		return
	}
	refs, err := s.svc.ListExternalRefs(r.Context(), req.EntityType, req.EntityID)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"external_refs": refs,
	})
}

func (s *Server) handleDeleteExternalRef(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	var req service.DeleteExternalRefInput
	if !decodeJSON(w, r, &req, false) {
		return
	}
	if err := s.svc.DeleteExternalRef(r.Context(), caller, req); err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
