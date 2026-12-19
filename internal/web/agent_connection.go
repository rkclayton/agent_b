package web

import (
	"net/http"
	"sync"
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
	sessionAgents      map[string]string
	sessionConnections map[string]string
}

func newPendingAgentConnectionState() pendingAgentConnectionState {
	return pendingAgentConnectionState{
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

// The old catalog-wide route is retired. Older clients see an empty change map.
func (s *Server) agentConnectionChanges() map[string]pendingAgentConnection {
	return map[string]pendingAgentConnection{}
}

func (s *Server) agentConnection(w http.ResponseWriter, r *http.Request, _ string) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	writeError(w, http.StatusGone, "Choose a model in the chat header.", "model")
}
