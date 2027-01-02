package web

import (
	"net"
	"net/http"
)

func (s *Server) promptInspection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		method(w)
		return
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	s.agentChangeMu.Lock()
	defer s.agentChangeMu.Unlock()
	if s.runner == nil || s.registry == nil {
		writeError(w, http.StatusServiceUnavailable, "Prompt inspection is unavailable.", "")
		return
	}
	query := r.URL.Query()
	id, agentID, mode := query.Get("session"), query.Get("agent"), query.Get("view")
	if len(id) > 160 || len(agentID) > 160 || mode != "" && mode != "preview" && mode != "last" && mode != "opening" {
		writeError(w, http.StatusBadRequest, "Choose a valid chat, agent and prompt view.", "")
		return
	}
	if mode == "opening" {
		id, agentID = "", ""
	}
	selected, loaded := s.registry.Loaded(id)
	if id != "" && !loaded {
		writeError(w, http.StatusNotFound, "Open the chat before inspecting its prompt.", "session")
		return
	}
	view, err := s.runner.InspectPrompt(selected, agentID, mode)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error(), "")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if mode == "opening" {
		writeJSON(w, http.StatusOK, map[string]any{"prompt": view})
		return
	}
	options := make([]map[string]string, 0)
	for _, profile := range s.ConfigSnapshot().Agents {
		options = append(options, map[string]string{"id": profile.StableID(), "name": profile.Name})
	}
	writeJSON(w, http.StatusOK, map[string]any{"prompt": view, "agents": options})
}
