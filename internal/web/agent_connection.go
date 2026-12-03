package web

import (
	"net/http"
	"sync"
	"time"

	"harness/internal/config"
	"harness/internal/events"
)

type pendingAgentConnection struct {
	AgentID     string `json:"agent_id"`
	Role        string `json:"role"`
	From        string `json:"from"`
	To          string `json:"to"`
	RequestedAt string `json:"requested_at"`
}

type pendingAgentConnectionState struct {
	mu                 sync.Mutex
	agents             map[string]pendingAgentConnection
	sessionAgents      map[string]string
	sessionConnections map[string]string
}

func newPendingAgentConnectionState() pendingAgentConnectionState {
	return pendingAgentConnectionState{
		agents:             map[string]pendingAgentConnection{},
		sessionAgents:      map[string]string{},
		sessionConnections: map[string]string{},
	}
}

func (s *pendingAgentConnectionState) queueSessionAgent(sessionID, agentID string) {
	s.mu.Lock()
	s.sessionAgents[sessionID] = agentID
	s.mu.Unlock()
}

func (s *pendingAgentConnectionState) takeSessionAgents() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	pending := s.sessionAgents
	s.sessionAgents = map[string]string{}
	return pending
}

func (s *pendingAgentConnectionState) queueSessionConnection(sessionID, connectionID string) {
	s.mu.Lock()
	s.sessionConnections[sessionID] = connectionID
	s.mu.Unlock()
}

func (s *pendingAgentConnectionState) takeSessionConnections() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	pending := s.sessionConnections
	s.sessionConnections = map[string]string{}
	return pending
}

// Applying a model change waits until the agent's open chats are idle.
const (
	roleB = "b"
)

func (s *Server) agentConnectionChanges() map[string]pendingAgentConnection {
	s.pendingConnections.mu.Lock()
	defer s.pendingConnections.mu.Unlock()
	result := make(map[string]pendingAgentConnection, len(s.pendingConnections.agents))
	for id, change := range s.pendingConnections.agents {
		result[id] = change
	}
	return result
}

func (s *Server) agentConnection(w http.ResponseWriter, r *http.Request, agentID string) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		Action       string `json:"action"`
		Role         string `json:"role"`
		ConnectionID string `json:"connection_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Action == "cancel" {
		s.pendingConnections.mu.Lock()
		change, exists := s.pendingConnections.agents[agentID]
		if exists {
			delete(s.pendingConnections.agents, agentID)
		}
		s.pendingConnections.mu.Unlock()
		if !exists {
			writeError(w, http.StatusNotFound, "no pending connection change", "agent_id")
			return
		}
		s.bus.Publish(events.New(events.AgentConnectionChange, "", "", map[string]any{"status": "cancelled", "agent_id": agentID, "from": change.From, "to": change.To}))
		writeJSON(w, http.StatusOK, map[string]any{"status": "cancelled", "agent_id": agentID})
		return
	}
	if body.Action != "set" {
		writeError(w, http.StatusBadRequest, "action must be set, or cancel", "action")
		return
	}
	// An absent role is b: every caller that predates this item, including the
	// strip's switcher, keeps working without knowing a role exists.
	role := body.Role
	if role == "" {
		role = roleB
	}
	cfg := s.ConfigSnapshot()
	agent, ok := cfg.Agent(agentID)
	if !ok {
		writeError(w, http.StatusNotFound, "agent not found", "agent_id")
		return
	}
	if role != roleB {
		writeError(w, http.StatusBadRequest, "role must be b", "role")
		return
	}
	if s.registry == nil {
		writeError(w, http.StatusServiceUnavailable, "agent runtime unavailable", "agent_id")
		return
	}
	if body.ConnectionID == "" {
		writeError(w, http.StatusBadRequest, "connection_id is required for b", "connection_id")
		return
	}
	if runnable, reason := s.registry.ConnectionRunnable(body.ConnectionID); !runnable {
		writeError(w, http.StatusBadRequest, reason, "connection_id")
		return
	}
	current := agent.ConnectionFor(role)
	if connection, found := cfg.AgentConnection(agentID, role); found {
		current = connection.ID
	}
	if body.ConnectionID == current {
		s.pendingConnections.mu.Lock()
		change, pending := s.pendingConnections.agents[agentID]
		s.pendingConnections.mu.Unlock()
		if pending {
			writeJSON(w, http.StatusAccepted, map[string]any{"status": "pending", "change": change})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "applied", "agent_id": agentID, "connection_id": body.ConnectionID})
		return
	}
	change := pendingAgentConnection{AgentID: agentID, Role: roleB, From: current, To: body.ConnectionID, RequestedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	s.pendingConnections.mu.Lock()
	s.pendingConnections.agents[agentID] = change
	s.pendingConnections.mu.Unlock()
	s.bus.Publish(events.New(events.AgentConnectionChange, "", "", map[string]any{"status": "pending", "change": change}))
	if s.tryAgentIdle != nil {
		s.tryAgentIdle(agentID)
	}
	if _, pending := s.agentConnectionChanges()[agentID]; pending {
		writeJSON(w, http.StatusAccepted, map[string]any{"status": "pending", "change": change})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "applied", "agent_id": agentID, "connection_id": body.ConnectionID})
}

func (s *Server) applyPendingAgentConnection(agentID string) {
	s.pendingConnections.mu.Lock()
	change, exists := s.pendingConnections.agents[agentID]
	if exists {
		delete(s.pendingConnections.agents, agentID)
	}
	s.pendingConnections.mu.Unlock()
	if !exists {
		return
	}

	s.mu.Lock()
	index := -1
	for i := range s.cfg.Agents {
		if config.AgentID(s.cfg.Agents[i].Name) == agentID {
			index = i
			break
		}
	}
	if index < 0 {
		s.mu.Unlock()
		s.restorePendingAgentConnection(change)
		s.bus.Publish(events.New(events.Error, "", "", map[string]any{"where": "agent_connection_change", "message": "agent not found: " + agentID}))
		return
	}
	previous := s.cfg.Agents
	s.cfg.Agents = append([]config.Agent(nil), previous...)
	s.cfg.Agents[index].AssignModel(change.To)
	save := func() error { return s.cfg.Save(s.configPath) }
	if s.profiles != nil {
		save = s.profiles.SaveActive
	}
	if err := save(); err != nil {
		s.cfg.Agents = previous
		s.mu.Unlock()
		s.restorePendingAgentConnection(change)
		s.bus.Publish(events.New(events.Error, "", "", map[string]any{"where": "agent_connection_change", "message": err.Error()}))
		return
	}
	masked := s.cfg.Masked()
	s.mu.Unlock()
	if s.runner != nil {
		s.runner.Configure(s.ConfigSnapshot())
	}
	if s.registry != nil {
		if err := s.registry.ApplyAgentBinding(agentID); err != nil {
			s.bus.Publish(events.New(events.Error, "", "", map[string]any{"where": "agent_connection_change", "message": err.Error()}))
		}
	}
	s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))
	s.bus.Publish(events.New(events.AgentConnectionChange, "", "", map[string]any{"status": "applied", "agent_id": agentID, "from": change.From, "to": change.To}))
}

func (s *Server) restorePendingAgentConnection(change pendingAgentConnection) {
	s.pendingConnections.mu.Lock()
	if _, replaced := s.pendingConnections.agents[change.AgentID]; !replaced {
		s.pendingConnections.agents[change.AgentID] = change
	}
	s.pendingConnections.mu.Unlock()
}
