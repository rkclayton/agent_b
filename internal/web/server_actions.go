package web

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
)

func (s *Server) retryAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var b struct {
		ID      string `json:"session_id"`
		Run     string `json:"run_id"`
		Preview *bool  `json:"preview"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.Preview == nil {
		writeError(w, 400, "Specify whether to preview Retry.", "preview")
		return
	}
	if s.projector == nil || s.scheduler == nil {
		writeError(w, 503, "Retry unavailable.", "run_id")
		return
	}
	user, calls := s.projector.RetryRecord(b.ID, b.Run)
	if user == "" || s.fileUndo == nil {
		writeError(w, 409, "Retry is only available for the latest completed answer.", "run_id")
		return
	}
	if *b.Preview {
		files, _, err := s.fileUndo.Files(b.ID, b.Run)
		if err != nil {
			writeError(w, 409, "Could not check file changes.", "run_id")
			return
		}
		n := len(files)
		heading := "Runs this message again"
		if n > 0 {
			heading = fmt.Sprintf("Undoes %d file change%s, then runs again", n, pluralRetry(n))
		}
		var lines []string
		for _, kind := range [][2]string{{"call_service", "service call"}, {"shell", "command"}, {"run_script", "script"}, {"process", "process action"}, {"remember", "memory write"}, {"cronjob", "schedule action"}, {"image", "image request"}, {"fetch_url", "web request"}, {"web_search", "web search"}, {"ask_photo", "photo request"}, {"schedule_state", "schedule state action"}, {"todo", "task action"}, {"code", "language server action"}} {
			if k := calls[kind[0]]; k > 0 {
				suffix := pluralRetry(k)
				if kind[0] == "web_search" && k > 1 {
					suffix = "es"
				}
				lines = append(lines, fmt.Sprintf("%d %s%s", k, kind[1], suffix))
			}
		}
		warning := ""
		if len(lines) > 0 {
			warning = strings.Join(lines, " and ") + " will run again and cannot be undone."
		}
		writeJSON(w, 200, map[string]any{"files": n, "heading": heading, "warning": warning})
		return
	}
	ctx := r.Context()
	if pairing, _ := ctx.Value(pairedDeviceContextKey{}).(string); pairing != "" {
		ctx = agent.WithPhoneOutput(ctx, pairing)
	}
	result, err := s.scheduler.Retry(ctx, b.ID, b.Run, user, s.fileUndo)
	if err != nil {
		writeError(w, 409, err.Error(), "run_id")
		return
	}
	writeJSON(w, 202, result)
}

func pluralRetry(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

func (s *Server) message(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		SessionID   string              `json:"session_id"`
		Text        string              `json:"text"`
		Attachments []events.Attachment `json:"attachments,omitempty"`
	}
	if !decode(w, r, &body) {
		return
	}
	// A SUBMIT THAT CAN BE REPEATED. Siri retries on a flaky network, and a
	// retried request that starts a SECOND run is worse than one that fails. The key is a
	// header, so the body shape is unchanged for every existing caller.
	key := idempotencyKeyOf(r)
	if len(key) > idempotencyKeyMax {
		writeError(w, http.StatusBadRequest, "Idempotency-Key is too long", "Idempotency-Key")
		return
	}
	// The session AS THE CALLER NAMED IT, before the voice default is resolved. A voice
	// request names none, and its retry names none either, so the pair has to be the
	// caller's words rather than what they resolved to — otherwise the retry would miss
	// and start the second run this exists to prevent.
	submittedSession := strings.TrimSpace(body.SessionID)
	if reply, found := s.submissions.remembered(key, submittedSession); found {
		// The same answer as the first time, and no second run.
		writeJSON(w, reply.status, reply.body)
		return
	}
	if strings.TrimSpace(body.SessionID) == "" {
		writeError(w, http.StatusBadRequest, "session_id is required", "session_id")
		return
	}
	source, requestID := "", ""
	if pairedDeviceAuthenticated(r) {
		source = "phone"
		requestID, _ = r.Context().Value(pairedSubmitRequestKey{}).(string)
	}
	if requestID != "" && s.registry != nil {
		found, err := s.registry.SubmittedRequest(body.SessionID, requestID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not read submission history", "request_id")
			return
		}
		if found {
			writeJSON(w, http.StatusAccepted, map[string]string{"run_id": ""})
			return
		}
	}
	attachments, err := s.validateMessageAttachments(body.SessionID, body.Attachments)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "attachments")
		return
	}
	if strings.TrimSpace(body.Text) == "" && len(attachments) == 0 {
		writeError(w, http.StatusBadRequest, "text or attachments required", "text")
		return
	}
	ctx := r.Context()
	if pairing, _ := ctx.Value(pairedDeviceContextKey{}).(string); pairing != "" {
		ctx = agent.WithPhoneOutput(ctx, pairing)
	}
	result, err := s.scheduler.SubmitAttachmentsFromReopening(ctx, body.SessionID, body.Text, attachments, source, requestID)
	if err != nil {
		status := 400
		if strings.Contains(err.Error(), "in progress") || strings.Contains(err.Error(), "queue full") {
			status = 409
		}
		writeError(w, status, err.Error(), "session_id")
		return
	}
	if store := s.chatState.storeSnapshot(); store != nil {
		_ = store.SetArchived(body.SessionID, false)
	}
	s.submissions.remember(key, submittedSession, 202, result)
	writeJSON(w, 202, result)
}

func (s *Server) withdrawQueuedMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		SessionID string `json:"session_id"`
		MessageID string `json:"message_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.SessionID == "" || body.MessageID == "" {
		writeError(w, http.StatusBadRequest, "session_id and message_id are required", "message_id")
		return
	}
	draft, removed := s.scheduler.WithdrawQueued(body.SessionID, body.MessageID)
	if !removed {
		writeError(w, http.StatusConflict, "Message is no longer queued", "message_id")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"draft": map[string]any{"text": draft.Content, "attachments": draft.Attachments}})
}

func (s *Server) stop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		SessionID string `json:"session_id"`
		All       bool   `json:"all"`
	}
	if !decode(w, r, &body) {
		return
	}
	s.cancelProbes(body.SessionID, body.All)
	stopped, draft := s.scheduler.StopWithDraft(body.SessionID, body.All)
	result := map[string]any{"stopped": stopped}
	if draft != nil {
		result["draft"] = map[string]any{"text": draft.Content, "attachments": draft.Attachments}
	}
	writeJSON(w, 200, result)
}

func (s *Server) hostWindow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		Action string `json:"action"`
		Title  string `json:"title"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Action != "minimize" && body.Action != "maximize" && body.Action != "close" && body.Action != "title" {
		writeError(w, http.StatusBadRequest, "action must be minimize, maximize, close, or title", "action")
		return
	}
	if body.Action == "title" && (body.Title != strings.TrimSpace(body.Title) || (!strings.HasPrefix(body.Title, "Agent_b - ") && body.Title != "Agent_b") || strings.ContainsAny(body.Title, "\r\n") || len([]rune(body.Title)) > 100) {
		writeError(w, http.StatusBadRequest, "title must be Agent_b or Agent_b - followed by a chat name", "title")
		return
	}
	if s.hostWindowAction == nil || !s.hostWindowAction(body.Action, body.Title) {
		if body.Action != "title" {
			log.Printf("host window press: button=%s route=page no window held", body.Action)
		}
		writeError(w, http.StatusConflict, "native host window is unavailable", "action")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"action": body.Action})
}

func (s *Server) cancelProbes(sessionID string, all bool) {
	if all {
		s.connectionChecks.cancelAllProbes()
		return
	}
	if item, ok := s.registry.Get(sessionID); ok {
		s.connectionChecks.cancelProbe(item.ConnectionID)
	}
}
func (s *Server) approve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		SessionID string `json:"session_id"`
		CallID    string `json:"call_id"`
		Decision  string `json:"decision"`
		Answer    string `json:"answer"`
	}
	if !decode(w, r, &body) {
		return
	}
	if s.runner == nil {
		writeError(w, 409, "runtime unavailable", "call_id")
		return
	}
	var before func()
	if body.Decision == "operator_mode" {
		if pairedDeviceAuthenticated(r) || s.operatorOwnedRequest(r) != nil {
			writeError(w, http.StatusForbidden, "Run as you can be enabled only by a local process owned by the Windows account that launched Agent_b", "decision")
			return
		}
		before = func() { s.setOperatorContext(true, "enabled from shell approval card", 0) }
	}
	// item 351: a paired phone's "approve" is its plain yes (docs/app-message-v1.md). On a
	// card that offers a saved scope the desktop's "approve" is "Always allow"; the phone
	// draws no such button, so its yes grants what the desktop's "Just once" grants.
	if pairedDeviceAuthenticated(r) && body.Decision == "approve" {
		body.Decision = "once"
	}
	var err error
	if strings.TrimSpace(body.Answer) != "" {
		err = s.runner.Gate().AnswerQuestion(body.SessionID, body.CallID, body.Answer)
		body.Decision = "answered"
	} else {
		err = s.runner.Gate().DecideWith(body.SessionID, body.CallID, body.Decision, before)
	}
	if err != nil {
		status := 400
		if strings.Contains(err.Error(), "not found") {
			status = 404
		}
		writeError(w, status, err.Error(), "call_id")
		return
	}
	writeJSON(w, 200, map[string]any{"session_id": body.SessionID, "call_id": body.CallID, "decision": body.Decision})
}
func (s *Server) standingGrants(w http.ResponseWriter, r *http.Request) {
	if s.runner == nil {
		writeError(w, http.StatusConflict, "runtime unavailable", "runtime")
		return
	}
	switch r.Method {
	case http.MethodPost:
		var body struct {
			ID string `json:"id"`
		}
		if !decode(w, r, &body) {
			return
		}
		if err := s.runner.Gate().RevokeStandingGrant(body.ID); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "id")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"revoked": body.ID})
	case http.MethodGet:
		grants := s.runner.Gate().StandingGrants()
		for index := range grants {
			grant := &grants[index]
			if grant.Kind != "folder" || !filepath.IsAbs(grant.Subject) {
				continue
			}
			if info, err := os.Stat(grant.Subject); err == nil {
				switch {
				case info.IsDir():
					grant.PathType = "folder"
				case info.Mode().IsRegular():
					grant.PathType = "file"
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"standing_grants": grants})
	default:
		method(w)
	}
}
func (s *Server) toggleTool(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	name := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/tools/"), "/")
	// name is the path segment again, as a device's `tool` body carries it.
	var body struct {
		Name      string `json:"name"`
		SessionID string `json:"session_id"`
		AgentID   string `json:"agent_id"`
		Enabled   bool   `json:"enabled"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Name != "" && body.Name != name {
		writeError(w, http.StatusBadRequest, "name differs from the path", "name")
		return
	}
	if body.AgentID == "" {
		item, ok := s.registry.Get(body.SessionID)
		if !ok {
			writeError(w, 404, "session not found", "session_id")
			return
		}
		if item.IsClosed() {
			writeError(w, 409, "session is closed", "session_id")
			return
		}
		body.AgentID = item.AgentID
	}
	if body.AgentID == "agent_b" && name != "image" {
		writeError(w, http.StatusBadRequest, "agent_b tools are read-only", "agent_id")
		return
	}
	s.mu.Lock()
	foundAgent, foundTool := false, false
	var previous config.Agent
	var changed int
	for i := range s.cfg.Agents {
		if config.AgentID(s.cfg.Agents[i].Name) != body.AgentID {
			continue
		}
		foundAgent = true
		previous, changed = s.cfg.Agents[i], i
		selected := map[string]bool{}
		for _, tool := range s.cfg.Agents[i].Toolset {
			selected[tool] = true
		}
		if _, known := selected[name]; known {
			foundTool = true
		}
		for _, known := range config.FullToolset() {
			if known == name {
				foundTool = true
			}
		}
		if body.Enabled {
			selected[name] = true
		} else {
			delete(selected, name)
		}
		next := []string{}
		for _, known := range config.FullToolset() {
			if selected[known] {
				next = append(next, known)
			}
		}
		if foundTool {
			s.cfg.Agents[i].Toolset = next
			s.cfg.Agents[i].ToolsetCustomized = true
		}
		break
	}
	var saveErr error
	if foundAgent && foundTool {
		saveErr = s.saveProfileConfig(*s.cfg)
		if saveErr != nil {
			s.cfg.Agents[changed] = previous
		}
	}
	s.mu.Unlock()
	if !foundAgent {
		writeError(w, 404, "agent not found", "agent_id")
		return
	}
	if !foundTool {
		writeError(w, 404, "tool not found", "name")
		return
	}
	if saveErr != nil {
		writeError(w, 500, saveErr.Error(), "config")
		return
	}
	if s.runner != nil {
		s.runner.Configure(s.ConfigSnapshot())
	}
	enabled := map[string]bool{}
	cfg := s.ConfigSnapshot()
	agent, _ := cfg.Agent(body.AgentID)
	for _, tool := range agent.Toolset {
		enabled[tool] = true
	}
	s.registry.ApplyAgentToolset(body.AgentID, enabled)
	s.bus.Publish(events.New(events.AgentTools, "", "", map[string]any{"agent": phoneAgent(cfg, *agent)}))
	response := map[string]any{"agent_id": body.AgentID, "name": name, "enabled": body.Enabled}
	deferredChats := 0
	for _, affected := range s.registry.List() {
		if affected.AgentIDCopy() == body.AgentID && !affected.IsClosed() {
			effective := affected.ToolEnabled(name)
			deferred := effective != body.Enabled && name != "image"
			if deferred {
				deferredChats++
			}
			s.bus.Publish(events.New(events.ToolToggled, affected.ID, "", map[string]any{"agent_id": body.AgentID, "name": name, "enabled": effective, "deferred": deferred}))
			if affected.ID == body.SessionID {
				response["effective_enabled"], response["deferred"] = effective, deferred
			}
			if s.runner != nil {
				s.runner.PublishBudget(r.Context(), affected)
			}
		}
	}
	if deferredChats > 0 {
		response["deferred_chats"] = deferredChats
	}
	writeJSON(w, 200, response)
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/stats/"), "/"), "/")
	if len(parts) == 0 || parts[0] == "" || s.statsState == nil {
		writeError(w, http.StatusNotFound, "agent stats not found", "agent_id")
		return
	}
	agentID := parts[0]
	a, ok := s.ConfigSnapshot().Agent(agentID)
	if !ok || !config.ValidAgentOwnerID(a.OwnerID) {
		writeError(w, http.StatusNotFound, "agent not found", "agent_id")
		return
	}
	if r.Method == http.MethodGet && len(parts) == 1 {
		ledger := s.statsState.Snapshot(a.OwnerID)
		ledger.AgentID = config.AgentID(a.Name)
		writeJSON(w, http.StatusOK, ledger)
		return
	}
	if r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "clear" {
		if err := s.operatorOwnedRequest(r); err != nil {
			writeError(w, http.StatusForbidden, "clearing stats requires a verified local process of the user", "agent_id")
			return
		}
		var body struct {
			Confirm bool `json:"confirm"`
		}
		if !decode(w, r, &body) {
			return
		}
		if !body.Confirm {
			writeError(w, http.StatusBadRequest, "confirmation is required", "confirm")
			return
		}
		if err := s.statsState.Clear(a.OwnerID); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "stats")
			return
		}
		s.bus.Publish(events.New(events.StatsCleared, "", "", map[string]any{"agent_id": agentID}))
		ledger := s.statsState.Snapshot(a.OwnerID)
		ledger.AgentID = config.AgentID(a.Name)
		writeJSON(w, http.StatusOK, ledger)
		return
	}
	method(w)
}

func (s *Server) agentAction(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/agents/"), "/"), "/")
	if len(parts) == 2 && parts[1] == "connection" {
		s.agentConnection(w, r, parts[0])
		return
	}
	if len(parts) != 3 || parts[1] != "memory" || parts[2] != "flush" || r.Method != http.MethodPost {
		method(w)
		return
	}
	if err := s.operatorOwnedRequest(r); err != nil {
		writeError(w, http.StatusForbidden, "flushing memory requires a verified local process of the user", "agent_id")
		return
	}
	if s.memoryState == nil || s.registry == nil {
		writeError(w, http.StatusServiceUnavailable, "memory runtime unavailable", "memory")
		return
	}
	agentID := parts[0]
	a, ok := s.ConfigSnapshot().Agent(agentID)
	if !ok || !config.ValidAgentOwnerID(a.OwnerID) {
		writeError(w, http.StatusNotFound, "agent not found", "agent_id")
		return
	}
	var body struct {
		Workspace string `json:"workspace"`
		Confirm   bool   `json:"confirm"`
	}
	if !decode(w, r, &body) {
		return
	}
	workspace := filepath.Clean(strings.TrimSpace(body.Workspace))
	if workspace == "." || !filepath.IsAbs(workspace) {
		writeError(w, http.StatusBadRequest, "folder must be an absolute path", "workspace")
		return
	}
	agentEntries, err := s.memoryState.CountAgent(agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "memory")
		return
	}
	workspaceEntries, err := s.memoryState.Count(workspace)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "memory")
		return
	}
	if !body.Confirm {
		writeJSON(w, http.StatusOK, map[string]any{"agent_id": agentID, "workspace": workspace, "agent_entries": agentEntries, "workspace_entries": workspaceEntries})
		return
	}
	if err := s.memoryState.ClearAgent(agentID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "memory")
		return
	}
	if err := s.memoryState.Clear(workspace); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "memory")
		return
	}
	s.registry.ClearAgentMemory(agentID)
	s.registry.ClearWorkspaceMemory(workspace)
	s.bus.Publish(events.New(events.MemoryFlushed, "", "", map[string]any{"agent_id": agentID, "workspace": workspace, "agent_entries": agentEntries, "workspace_entries": workspaceEntries}))
	writeJSON(w, http.StatusOK, map[string]any{"agent_id": agentID, "workspace": workspace, "agent_entries": agentEntries, "workspace_entries": workspaceEntries})
}

// START WHEN I SIGN IN is Windows' own switch. The one entry is a per-user
// Run value that Settings -> Apps -> Startup lists as Agent_b and can turn off; this
// reads and writes that same entry, so the two switches never disagree. On, it starts
// exactly as the Start-menu shortcut does: through the hidden host, with its window.
func (s *Server) signInStart(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.Enabled == nil {
			writeError(w, http.StatusBadRequest, "enabled is required", "enabled")
			return
		}
		if *body.Enabled {
			_ = os.Remove(filepath.Join(s.roots.Data, "autostart-disabled"))
		}
		if err := setSignInStart(*body.Enabled, s.signInCommand()); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "enabled")
			return
		}
	default:
		method(w)
		return
	}
	enabled, err := signInStartEnabled()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "enabled")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": enabled})
}

// the start-at-sign-in entry. The key paths are variables only so tests
// can point them at a scratch key; nothing else changes them.
const signInValue = "Agent_b"

var (
	signInRunKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	signInApprovedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
)

func (s *Server) signInCommand() string {
	application := s.roots.Application
	return fmt.Sprintf(`"%s" -installed-launch -at-logon -config "%s" -app-root "%s" -data-root "%s"`,
		filepath.Join(application, "Agent_b.exe"), s.configPath, application, s.roots.Data)
}
