package web

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/skills"
	"harness/internal/stats"
)

type retryInput struct {
	ID      string `json:"session_id"`
	Run     string `json:"run_id"`
	Preview *bool  `json:"preview"`
}

func (s *Server) retryAnswer(w http.ResponseWriter, r *http.Request) {
	pageOp(w, r, s.retry)
}

func (s *Server) retry(c caller, b retryInput) reply {
	if b.Preview == nil {
		return errorReply(400, "Specify whether to preview Retry.", "preview")
	}
	if s.projector == nil || s.scheduler == nil {
		return errorReply(503, "Retry unavailable.", "run_id")
	}
	user, calls := s.projector.RetryRecord(b.ID, b.Run)
	if user == "" || s.fileUndo == nil {
		return errorReply(409, "Retry is only available for the latest completed answer.", "run_id")
	}
	if *b.Preview {
		files, _, err := s.fileUndo.Files(b.ID, b.Run)
		if err != nil {
			return errorReply(409, "Could not check file changes.", "run_id")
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
		return jsonReply(200, map[string]any{"files": n, "heading": heading, "warning": warning})
	}
	result, err := s.scheduler.Retry(c.runContext(), b.ID, b.Run, user, s.fileUndo)
	if err != nil {
		return errorReply(409, err.Error(), "run_id")
	}
	return jsonReply(202, result)
}

// runContext is the caller's context, marked so a phone's run sends its output there.
func (c caller) runContext() context.Context {
	if c.device != "" {
		return agent.WithPhoneOutput(c.ctx, c.device)
	}
	return c.ctx
}

func pluralRetry(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

type messageInput struct {
	SessionID   string              `json:"session_id"`
	Text        string              `json:"text"`
	Attachments []events.Attachment `json:"attachments,omitempty"`
}

func (s *Server) message(w http.ResponseWriter, r *http.Request) {
	pageOp(w, r, func(c caller, body messageInput) reply {
		// A SUBMIT THAT CAN BE REPEATED. Siri retries on a flaky network, and a
		// retried request that starts a SECOND run is worse than one that fails. The key is a
		// header, so the body shape is unchanged for every existing caller.
		return s.submitMessage(c, idempotencyKeyOf(r), body)
	})
}

func (s *Server) submitMessage(c caller, key string, body messageInput) reply {
	if len(key) > idempotencyKeyMax {
		return errorReply(http.StatusBadRequest, "Idempotency-Key is too long", "Idempotency-Key")
	}
	// The session AS THE CALLER NAMED IT, before the voice default is resolved. A voice
	// request names none, and its retry names none either, so the pair has to be the
	// caller's words rather than what they resolved to — otherwise the retry would miss
	// and start the second run this exists to prevent.
	submittedSession := strings.TrimSpace(body.SessionID)
	if key != "" {
		unlock := s.submissions.lockSend(key)
		defer unlock()
	}
	if earlier, found := s.submissions.remembered(key, submittedSession); found {
		// The same answer as the first time, and no second run.
		return jsonReply(earlier.status, earlier.body)
	}
	if strings.TrimSpace(body.SessionID) == "" {
		return errorReply(http.StatusBadRequest, "session_id is required", "session_id")
	}
	source, requestID := "", ""
	if c.paired {
		source, requestID = "phone", c.requestID
	}
	if requestID != "" && s.registry != nil {
		found, err := s.registry.SubmittedRequest(body.SessionID, requestID)
		if err != nil {
			return errorReply(http.StatusInternalServerError, s.operationFailure("request", "Send message", "read submission history", err), "request_id")
		}
		if found {
			return jsonReply(http.StatusAccepted, map[string]string{"run_id": ""})
		}
	}
	attachments, err := s.validateMessageAttachments(body.SessionID, body.Attachments)
	if err != nil {
		return errorReply(http.StatusBadRequest, err.Error(), "attachments")
	}
	if strings.TrimSpace(body.Text) == "" && len(attachments) == 0 {
		s.recordCause("request", "Send message", "validate", "empty", "invalid_args", nil)
		return errorReply(http.StatusBadRequest, "text or attachments required", "text")
	}
	for i := range attachments {
		s.attachmentState.identifyUpload(body.SessionID, &attachments[i])
	}
	result, err := s.scheduler.SubmitAttachmentsFromReopening(c.runContext(), body.SessionID, body.Text, attachments, source, requestID)
	if err != nil {
		status := 400
		if strings.Contains(err.Error(), "in progress") || strings.Contains(err.Error(), "queue full") {
			status = 409
		}
		return errorReply(status, s.operationFailure("request", "Send message", "queue", err), "session_id")
	}
	if store := s.chats.Store(); store != nil {
		if err := store.SetArchived(body.SessionID, false); err != nil {
			s.operationFailure("request", "Send message", "unarchive chat", err)
		}
	}
	s.submissions.remember(key, submittedSession, 202, result)
	return jsonReply(202, result)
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

type stopInput struct {
	SessionID  string `json:"session_id"`
	All        bool   `json:"all"`
	QueuedOnly bool   `json:"queued_only"`
}

func (s *Server) stop(w http.ResponseWriter, r *http.Request) { pageOp(w, r, s.stopRun) }

func (s *Server) stopRun(_ caller, body stopInput) reply {
	if body.QueuedOnly {
		return jsonReply(200, map[string]any{"stopped": s.scheduler.ReturnQueued(body.SessionID)})
	}
	s.agentNet.mu.Lock()
	if body.All {
		clear(s.agentNet.waiting)
	} else {
		delete(s.agentNet.waiting, body.SessionID)
	}
	s.agentNet.mu.Unlock()
	s.cancelProbes(body.SessionID, body.All)
	stopped, draft := s.scheduler.StopWithDraft(body.SessionID, body.All)
	result := map[string]any{"stopped": stopped}
	if draft != nil {
		result["draft"] = map[string]any{"text": draft.Content, "attachments": draft.Attachments}
	}
	return jsonReply(200, result)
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
	if body.Action == "title" && (body.Title != strings.TrimSpace(body.Title) || (!strings.HasPrefix(strings.ToLower(body.Title), "agent_b - ") && !strings.EqualFold(body.Title, "agent_b")) || strings.ContainsAny(body.Title, "\r\n") || len([]rune(body.Title)) > 100) {
		writeError(w, http.StatusBadRequest, "title must be agent_b or agent_b - followed by a chat name", "title")
		return
	}
	if body.Action == "title" {
		body.Title = "agent_b" + body.Title[len("agent_b"):]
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
		s.checks.CancelAllProbes()
		return
	}
	if item, ok := s.registry.Get(sessionID); ok {
		s.checks.CancelProbe(item.ConnectionID)
	}
}

type approveInput struct {
	Confirmed bool   `json:"confirmed,omitempty"`
	SessionID string `json:"session_id"`
	CallID    string `json:"call_id"`
	Decision  string `json:"decision"`
	Answer    string `json:"answer"`
}

func (s *Server) approve(w http.ResponseWriter, r *http.Request) { pageOp(w, r, s.decideCall) }

func (s *Server) decideCall(c caller, body approveInput) reply {
	if s.runner == nil {
		return errorReply(409, "runtime unavailable", "call_id")
	}
	if c.paired && body.Decision != "deny" && (body.Decision != "simplify" || strings.TrimSpace(body.Answer) != "") && !body.Confirmed && s.ConfigSnapshot().Approval.ConfirmOnPhone && s.runner.Gate().PhoneConfirmation(body.SessionID, body.CallID) {
		return problem(409, "confirmation_required")
	}
	var before func()
	// item 351: a paired phone's "approve" is its plain yes (docs/app-message-v1.md). On a
	// card that offers a saved scope the desktop's "approve" is "Always allow"; the phone
	// draws no such button, so its yes grants what the desktop's "Just once" grants.
	if c.paired && body.Decision == "approve" {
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
		return errorReply(status, err.Error(), "call_id")
	}
	return jsonReply(200, map[string]any{"session_id": body.SessionID, "call_id": body.CallID, "decision": body.Decision})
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

// toolInput is a tool switch. Name is the path segment again, as a device's `tool` body carries it.
type toolInput struct {
	Name      string `json:"name"`
	SessionID string `json:"session_id"`
	AgentID   string `json:"agent_id"`
	Enabled   bool   `json:"enabled"`
}

func (s *Server) toggleTool(w http.ResponseWriter, r *http.Request) {
	name := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/tools/"), "/")
	pageOp(w, r, func(c caller, body toolInput) reply { return s.switchTool(c, name, body) })
}

func (s *Server) switchTool(c caller, name string, body toolInput) reply {
	if body.Name != "" && body.Name != name {
		return errorReply(http.StatusBadRequest, "name differs from the path", "name")
	}
	if body.AgentID == "" {
		item, ok := s.registry.Get(body.SessionID)
		if !ok {
			return errorReply(404, "session not found", "session_id")
		}
		if item.IsClosed() {
			return errorReply(409, "session is closed", "session_id")
		}
		body.AgentID = item.AgentID
	}
	if body.AgentID == "agent_b" && name != "image" {
		return errorReply(http.StatusBadRequest, "agent_b tools are read-only", "agent_id")
	}
	s.mu.Lock()
	foundAgent, foundTool := false, false
	var previous config.Agent
	var changed int
	for i := range s.cfg.Agents {
		if s.cfg.Agents[i].StableID() != body.AgentID {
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
		return errorReply(404, "agent not found", "agent_id")
	}
	if !foundTool {
		return errorReply(404, "tool not found", "name")
	}
	if saveErr != nil {
		return errorReply(500, saveErr.Error(), "config")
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
				s.runner.PublishBudget(c.ctx, affected)
			}
		}
	}
	if deferredChats > 0 {
		response["deferred_chats"] = deferredChats
	}
	return jsonReply(200, response)
}

// Learned writes one change in what an agent knows to its ledger (item 3am).
func (s *Server) Learned(owner, kind, name, chat string) {
	if s.statsState != nil {
		s.statsState.Learn(owner, kind, name, chat)
	}
}

// learnedNow is counted from the notes and skills on disk each time it is asked for.
type learnedNow struct {
	Notes       int `json:"notes"`
	Skills      int `json:"skills"`
	YoursNotes  int `json:"yours_notes"`
	YoursSkills int `json:"yours_skills"`
}

func (s *Server) writeAgentStats(w http.ResponseWriter, a config.Agent) {
	ledger := s.statsState.Snapshot(a.OwnerID)
	ledger.AgentID = a.StableID()
	var now learnedNow
	if s.memoryState != nil {
		var err error
		if now.Notes, now.YoursNotes, err = s.memoryState.Learned(a.StableID()); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "memory")
			return
		}
	}
	owned, _ := skills.OwnedCatalog(skills.OwnerRoot(s.agentSkillsBase(), a.OwnerID))
	now.Skills = len(owned)
	if !a.SkillsDisabled {
		shared, _ := s.skillCatalog(a.StableID())
		for _, skill := range shared {
			if skill.Enabled {
				now.YoursSkills++
			}
		}
	}
	writeJSON(w, http.StatusOK, struct {
		stats.Ledger
		Learned learnedNow `json:"learned"`
	}{ledger, now})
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
		s.writeAgentStats(w, *a)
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
		s.writeAgentStats(w, *a)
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
	if a, ok := s.ConfigSnapshot().Agent(agentID); ok && agentEntries > 0 {
		s.Learned(a.OwnerID, "cleared", "all its notes, by you in Settings", "")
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
	if !signInSupported || (s.headless && !s.nativeDesktop) {
		writeJSON(w, http.StatusOK, map[string]any{"supported": false, "enabled": false})
		return
	}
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
	writeJSON(w, http.StatusOK, map[string]any{"supported": true, "enabled": enabled})
}

// the start-at-sign-in entry. The key paths are variables only so tests
// can point them at a scratch key; nothing else changes them.
const signInValue = "Agent_b"

var (
	signInRunKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	signInApprovedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
)

func (s *Server) signInCommand() string {
	return platformSignInCommand(s.roots.Application, s.configPath, s.roots.Data)
}
