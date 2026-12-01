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
