package web

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"harness/internal/config"
	"harness/internal/events"
)

type agentRequest struct {
	RemoveData     bool      `json:"remove_data"`
	SharedChats    bool      `json:"shared_chats"`
	Preview        string    `json:"preview"`
	Action         string    `json:"action"`
	ID             string    `json:"id"`
	SourceID       string    `json:"source_id"`
	Name           *string   `json:"name"`
	Prompt         *string   `json:"prompt"`
	Tools          *[]string `json:"tools"`
	Private        *bool     `json:"private"`
	Thinking       *bool     `json:"thinking"`
	Effort         *string   `json:"effort"`
	SkillsDisabled *bool     `json:"skills_disabled"`
	// item 3bz: the agent's default model ("" is no model) and the models it is offered on
	DefaultModel *string   `json:"default_model"`
	Models       *[]string `json:"models"`
}

func (s *Server) agentsEndpoint(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"agents": s.ConfigSnapshot().Agents})
		return
	}
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body agentRequest
	if !decode(w, r, &body) {
		return
	}
	s.agentChangeMu.Lock()
	defer s.agentChangeMu.Unlock()
	var preview agentRemoval
	if body.Action == "delete-preview" || (body.Action == "delete" && (body.RemoveData || body.Preview != "")) {
		var err error
		preview, err = s.removalInventory(r.Context(), body.ID)
		if err != nil {
			writeError(w, 400, "Agent data could not be counted: "+err.Error(), "agent")
			return
		}
		if body.Action == "delete-preview" {
			writeJSON(w, 200, preview)
			return
		}
		if body.Preview != preview.Token {
			writeError(w, 409, "Agent data changed. Open the confirmation again.", "agent")
			return
		}
	}
	name := ""
	if body.Name != nil {
		name = strings.TrimSpace(*body.Name)
	}
	s.mu.Lock()
	before := append([]config.Agent(nil), s.cfg.Agents...)
	connectionsBefore := append([]config.Connection(nil), s.cfg.Connections...)
	find := func(id string) int {
		for i := range s.cfg.Agents {
			if s.cfg.Agents[i].StableID() == id {
				return i
			}
		}
		return -1
	}
	changedID, deletedID := "", ""
	switch body.Action {
	case "add", "duplicate":
		source := find("agent_b")
		if source < 0 && len(s.cfg.Agents) > 0 {
			source = 0
		}
		if body.Action == "duplicate" && body.SourceID != "" {
			source = find(body.SourceID)
		}
		if source < 0 {
			s.mu.Unlock()
			writeError(w, 404, "source agent not found", "source_id")
			return
		}
		if name == "" {
			s.mu.Unlock()
			writeError(w, 400, "name is required", "name")
			return
		}
		next := s.cfg.Agents[source]
		next.Name = name
		next.PreviousNames = nil
		next.OwnerID = config.NewAgentOwnerID()
		next.ID = "agent-" + strings.TrimPrefix(next.OwnerID, "owner_")
		next.Skills = maps.Clone(next.Skills)
		if body.Action == "add" {
			next.SkillsDisabled = false
			if body.SkillsDisabled != nil {
				next.SkillsDisabled = *body.SkillsDisabled
			}
			if body.Prompt != nil {
				next.Prompt = *body.Prompt
			}
			if body.Tools != nil {
				next.Toolset = append([]string{}, (*body.Tools)...)
				next.ToolsetCustomized = true
			}
			if body.Private != nil {
				next.Private = *body.Private
			}
			if body.Effort != nil {
				next.Effort = *body.Effort
			}
		}
		next.B, next.Model, next.ModelAssignment, next.Models = "", "", nil, nil
		if body.DefaultModel != nil {
			next.SetAgentDefault(*body.DefaultModel)
		}
		s.cfg.Agents = append(s.cfg.Agents, next)
		changedID = next.StableID()
	case "update":
		index := find(body.ID)
		if index < 0 {
			s.mu.Unlock()
			writeError(w, 404, "agent not found", "id")
			return
		}
		builtIn := body.ID == "agent_b"
		next := s.cfg.Agents[index]
		next.ID = next.StableID()
		if !builtIn {
			if body.Name != nil && name == "" {
				s.mu.Unlock()
				writeError(w, 400, "name is required", "name")
				return
			}
			if body.Name != nil {
				next.PreviousNames = previousAgentNames(next, name)
				next.Name = name
			}
			if body.Prompt != nil {
				next.Prompt = *body.Prompt
			}
			if body.Tools != nil {
				next.Toolset = append([]string(nil), (*body.Tools)...)
				next.ToolsetCustomized = true
			}
			if body.Private != nil {
				next.Private = *body.Private
			}
		} else if (body.Name != nil && name != "agent_b") || (body.Prompt != nil && *body.Prompt != "") || (body.Private != nil && *body.Private) || (body.Tools != nil && !sameStrings(*body.Tools, s.cfg.Agents[index].Toolset)) {
			s.mu.Unlock()
			writeError(w, 400, "agent_b name, prompt and tools are read-only", "agent")
			return
		}
		if body.SkillsDisabled != nil {
			next.SkillsDisabled = *body.SkillsDisabled
		}
		if body.Effort != nil {
			next.Effort = strings.TrimSpace(*body.Effort)
		}
		if body.Models != nil {
			next.Models = append([]string(nil), (*body.Models)...)
		}
		if body.DefaultModel != nil {
			next.SetAgentDefault(*body.DefaultModel)
		} else if next.ModelAssignment != nil && next.ModelAssignment.ConnectionID != "" && !slices.Contains(next.Models, next.ModelAssignment.ConnectionID) {
			next.Models = append([]string{next.ModelAssignment.ConnectionID}, next.Models...)
		}
		s.cfg.Agents[index] = next
		changedID = next.StableID()
		if body.ID != changedID {
			for index := range s.cfg.Connections {
				if config.AgentID(s.cfg.Connections[index].AgentProfile) == body.ID {
					s.cfg.Connections[index].AgentProfile = changedID
				}
			}
		}
	case "delete":
		if body.ID == "agent_b" {
			s.mu.Unlock()
			writeError(w, 400, "agent_b cannot be deleted", "id")
			return
		}
		index := find(body.ID)
		if index < 0 {
			s.mu.Unlock()
			writeError(w, 404, "agent not found", "id")
			return
		}
		if !body.RemoveData {
			if err := s.preserveDeletedSkills(s.cfg.Agents[index].OwnerID, s.cfg.Agents[index].Skills); err != nil {
				s.mu.Unlock()
				writeError(w, 500, "Skill settings could not be kept. The agent is still present.", "agent")
				return
			}
		}
		deletedID = body.ID
		s.cfg.Agents = append(s.cfg.Agents[:index], s.cfg.Agents[index+1:]...)
		for index := range s.cfg.Connections {
			if config.AgentID(s.cfg.Connections[index].AgentProfile) == deletedID {
				s.cfg.Connections[index].AgentProfile = ""
			}
		}
	default:
		s.mu.Unlock()
		writeError(w, 400, "action must be add, duplicate, update or delete", "action")
		return
	}
	if body.DefaultModel != nil && *body.DefaultModel != "" && !s.hasConnectionLocked(*body.DefaultModel) {
		s.cfg.Agents = before
		s.mu.Unlock()
		writeError(w, 400, "No model by that name", "default_model")
		return
	}
	s.cfg.NormalizeAgentModels()
	if err := s.cfg.Validate(); err != nil {
		s.cfg.Agents = before
		s.cfg.Connections = connectionsBefore
		s.mu.Unlock()
		writeError(w, 400, err.Error(), "agent")
		return
	}
	if err := s.saveProfileConfig(*s.cfg); err != nil {
		s.cfg.Agents = before
		s.cfg.Connections = connectionsBefore
		s.mu.Unlock()
		writeError(w, 500, err.Error(), "config")
		return
	}
	masked := s.cfg.Masked()
	s.mu.Unlock()
	if s.runner != nil {
		s.runner.Configure(s.ConfigSnapshot())
	}
	message := ""
	partial := false
	if deletedID != "" {
		for _, chatID := range preview.Running {
			if item, ok := s.registry.Get(chatID); ok && item.OwnerIDCopy() == preview.ownerID {
				s.scheduler.StopReason(chatID, "user_stop")
			}
		}
		if body.RemoveData {
			message, partial = s.removeListedData(preview.ownerID, preview, body.SharedChats)
		} else {
			message = "Deleted agent. Notes, records, chats, skill settings and statistics kept."
		}
	} else if body.Action == "update" && s.registry != nil {
		_ = s.registry.RefreshAgentProfile(changedID)
	}
	s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))
	writeJSON(w, http.StatusOK, map[string]any{"agents": s.ConfigSnapshot().Agents, "agent_id": changedID, "message": message, "partial": partial})
}

func previousAgentNames(prior config.Agent, name string) []string {
	names := make([]string, 0, len(prior.PreviousNames)+1)
	for _, old := range prior.PreviousNames {
		if !strings.EqualFold(old, name) {
			names = append(names, old)
		}
	}
	if !strings.EqualFold(prior.Name, name) {
		names = append(names, prior.Name)
	}
	return names
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *Server) setOrQueueSessionAgent(sessionID, agentID string) bool {
	if err := s.registry.SetAgent(sessionID, agentID); err == nil {
		return false
	}
	s.pendingConnections.queueSessionAgent(sessionID, agentID)
	return true
}

func (s *Server) applyPendingSessionAgents() []string {
	pending := s.pendingConnections.takeSessionAgents()
	var changed []string
	for sessionID, agentID := range pending {
		if err := s.registry.SetAgent(sessionID, agentID); err != nil {
			s.pendingConnections.queueSessionAgent(sessionID, agentID)
		} else {
			changed = append(changed, sessionID)
		}
	}
	return changed
}

func (s *Server) setOrQueueSessionConnection(sessionID, connectionID string) bool {
	if err := s.registry.SetConnection(sessionID, connectionID); err == nil {
		return false
	}
	s.pendingConnections.queueSessionConnection(sessionID, connectionID)
	return true
}

func (s *Server) applyPendingSessionConnections() []string {
	pending := s.pendingConnections.takeSessionConnections()
	var changed []string
	for sessionID, connectionID := range pending {
		if err := s.registry.SetConnection(sessionID, connectionID); err != nil {
			s.pendingConnections.queueSessionConnection(sessionID, connectionID)
		} else {
			changed = append(changed, sessionID)
		}
	}
	return changed
}

// applyPendingChatModels applies "Model for this chat" choices made during a
// run, for every chat that is no longer running (item 345).
func (s *Server) applyPendingChatModels() []string {
	if s.registry == nil {
		return nil
	}
	var changed []string
	for _, item := range s.registry.List() {
		if snapshot := item.Snapshot(); snapshot.PendingModel != "" && !item.IsRunning() {
			if err := s.registry.ApplyPendingModel(snapshot.ID); err == nil {
				changed = append(changed, snapshot.ID)
			}
		}
	}
	return changed
}

func (s *Server) hasConnectionLocked(id string) bool {
	_, found := s.cfg.Connection(id)
	return found
}
