package web

import (
	"net/http"

	"harness/internal/tools"
)

func (s *Server) SetLanguageSetup(setup *tools.LanguageSetup) {
	s.languageSetup = setup
}

func (s *Server) codeSetup(w http.ResponseWriter, r *http.Request) {
	if s.languageSetup == nil || s.registry == nil {
		writeError(w, http.StatusServiceUnavailable, "language server setup is unavailable", "code")
		return
	}
	var request struct {
		SessionID string `json:"session_id"`
		Language  string `json:"language"`
		Action    string `json:"action"`
	}
	switch r.Method {
	case http.MethodGet:
		request.SessionID = r.URL.Query().Get("session_id")
	case http.MethodPost:
		if !s.operatorRequestAvailable() {
			writeError(w, http.StatusForbidden, "language server setup needs your local desktop", "code")
			return
		}
		if err := s.operatorOwnedRequest(r); err != nil {
			writeError(w, http.StatusForbidden, "language server setup needs your local desktop", "code")
			return
		}
		if !decode(w, r, &request) {
			return
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	chat, ok := s.registry.Get(request.SessionID)
	if !ok {
		writeError(w, http.StatusNotFound, "choose a chat with a project folder", "session_id")
		return
	}
	if r.Method == http.MethodPost {
		if err := s.languageSetup.Start(r.Context(), chat, request.Language, request.Action); err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "language")
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]bool{"accepted": true})
		return
	}
	rows, err := s.languageSetup.Rows(r.Context(), chat)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "session_id")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rows": rows})
}
