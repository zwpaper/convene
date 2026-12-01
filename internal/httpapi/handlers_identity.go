package httpapi

import "net/http"

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireCaller(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"actor":     caller.Actor,
		"principal": caller.Principal,
	})
}

func (s *Server) handleListActors(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireCaller(w, r); !ok {
		return
	}
	actors, err := s.svc.ListActors(r.Context())
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"actors": actors,
	})
}
