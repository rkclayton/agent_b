package web

import (
	"encoding/json"
	"net/http"
	"path/filepath"

	"harness/internal/events"
	"harness/internal/skills"
)

func (s *Server) skillEditor(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var q struct {
		skills.EditRequest
		AgentID string `json:"agent_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 50<<20)).Decode(&q); err != nil {
		writeError(w, 400, "Invalid skill edit or request over the size limit", "skills")
		return
	}
	base := filepath.Join(s.profileRoot(), "skills")
	owners := s.agentSkillsBase()
	s.mu.Lock()
	if q.AgentID != "" {
		agent, ok := s.cfg.Agent(q.AgentID)
		if !ok {
			s.mu.Unlock()
			writeError(w, 404, "Agent not found", "skills")
			return
		}
		base = skills.OwnerRoot(owners, agent.OwnerID)
	}
	doc, err := skills.Edit(base, q.AgentID != "", q.EditRequest)
	changed := err == nil && (q.Action == "save" || q.Action == "restore" || q.Action == "reset")
	if changed {
		clear(s.skillIndexes[:])
	}
	s.mu.Unlock()
	if err == nil && q.Action == "folder" {
		err = s.openFolder(filepath.Join(doc.Folder, "SKILL.md"))
	}
	if err != nil {
		writeError(w, 400, err.Error(), "skills")
		return
	}
	if changed {
		if s.runner != nil {
			s.runner.InvalidateSkillCosts()
		}
		s.captures.InvalidateRouteKinds()
		s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": s.ConfigSnapshot().Masked(), "skills": s.skillState()}))
	}
	writeJSON(w, 200, doc)
}
