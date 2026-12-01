package daemon

import (
	"net/http"

	"github.com/justinrush/q/internal/api"
)

func (s *Server) handleGitLab(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.GitLabState())
}

func (s *Server) handleGitLabRefresh(w http.ResponseWriter, r *http.Request) {
	var req api.GitLabRefreshRequest
	if !decode(w, r, &req) {
		return
	}

	if err := s.svc.KickGitLab(req.Instance); err != nil {
		writeServiceError(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, struct{}{})
}

func (s *Server) handleGitLabClose(w http.ResponseWriter, r *http.Request) {
	var req api.GitLabMRRequest
	if !decode(w, r, &req) {
		return
	}

	state, err := s.svc.CloseMR(r.Context(), req)
	if err != nil {
		writeServiceError(w, err)

		return
	}

	writeJSON(w, http.StatusOK, state)
}

func (s *Server) handleGitLabDraft(w http.ResponseWriter, r *http.Request) {
	var req api.GitLabMRRequest
	if !decode(w, r, &req) {
		return
	}

	state, err := s.svc.DraftMR(r.Context(), req)
	if err != nil {
		writeServiceError(w, err)

		return
	}

	writeJSON(w, http.StatusOK, state)
}
