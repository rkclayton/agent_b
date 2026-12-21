package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"harness/internal/chatstore"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/permissionpolicy"
	"harness/internal/projection"
	"harness/internal/runner"
	"harness/internal/session"
	workspaceinfo "harness/internal/workspace"
)

func (s *Server) sessions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		values := []projection.Snapshot{}
		if s.projector != nil && s.writers != nil {
			projected, err := s.projector.Snapshot(s.writers.SessionCursors())
			if err != nil {
				writeError(w, 500, err.Error(), "projection")
				return
			}
			for _, value := range projected {
				values = append(values, value)
			}
		}
		writeJSON(w, 200, values)
	case http.MethodPost:
		pageOp(w, r, s.createChat)
	default:
		method(w)
	}
}

type createChatInput struct {
	Label           string `json:"label"`
	AgentID         string `json:"agent_id"`
	ConnectionID    string `json:"connection_id"`
	SourceSessionID string `json:"source_session_id"`
	Role            string `json:"role"`
	Repository      string `json:"repository"`
	Folder          string `json:"folder"`
}

func (s *Server) createChat(c caller, body createChatInput) reply {
	if body.SourceSessionID != "" {
		if body.Label != "" || body.AgentID != "" || body.ConnectionID != "" || body.Role != "" || body.Repository != "" || body.Folder != "" {
			return errorReply(400, "source_session_id cannot be combined with overrides", "session")
		}
		item, err := s.registry.CreateOperatorLike(body.SourceSessionID)
		if err != nil {
			if !strings.Contains(err.Error(), "source session not found") {
				return errorReply(400, err.Error(), "session")
			}
			s.mu.RLock()
			agentID := s.cfg.DefaultAgentID()
			s.mu.RUnlock()
			item, err = s.registry.CreateOperatorRole("", agentID, "", "b")
			if err != nil {
				return errorReply(400, err.Error(), "session")
			}
		}
		if s.runner != nil {
			s.runner.PublishBudget(c.ctx, item)
		}
		return jsonReply(201, map[string]any{"session": item.Snapshot()})
	}
	if body.ConnectionID != "" {
		if runnable, reason := s.registry.ConnectionRunnable(body.ConnectionID); !runnable {
			return errorReply(http.StatusBadRequest, reason, "connection_id")
		}
	}

	if body.AgentID == "" {
		s.mu.RLock()
		body.AgentID = s.cfg.DefaultAgentID()
		s.mu.RUnlock()
	}
	role := body.Role
	if role == "" {
		role = "b"
	}
	if runnable, reason := s.registry.AgentRoleRunnable(body.AgentID, role); body.ConnectionID == "" && !runnable {
		return errorReply(400, reason, "agent_id")
	}
	var item *session.Session
	var err error
	if body.Folder != "" {
		if c.paired {
			defer s.chatState.lockForMutation()()
			item, err = s.registry.CreateOperatorChatInFolder(body.Label, body.AgentID, body.Folder, body.ConnectionID)
			if errors.Is(err, chatstore.ErrChatFolder) {
				return errorReply(http.StatusBadRequest, "chat_folder_invalid", "folder")
			}
			if err == nil {
				path, _ := item.WorkspaceLocation()
				s.chatState.refreshMutation(item.ID, path)
			}
		} else if body.Repository != "" || !filepath.IsAbs(body.Folder) {
			return errorReply(http.StatusBadRequest, "choose a local folder for this new chat", "folder")
		} else {
			item, err = s.registry.CreateWithPickedFolder(body.Label, body.AgentID, body.Folder, body.ConnectionID)
		}
	} else if body.Repository != "" {
		item, err = s.registry.CreateInRepository(body.Label, body.AgentID, body.Repository, body.ConnectionID)
	} else {
		item, err = s.registry.CreateOperatorRole(body.Label, body.AgentID, "", role, body.ConnectionID)
	}
	if err != nil {
		return errorReply(400, err.Error(), "session")
	}

	if s.runner != nil {
		s.runner.PublishBudget(c.ctx, item)
	}
	return jsonReply(201, map[string]any{"session": item.Snapshot()})
}

// setChatPermissions is one chat's permissions change, for the PC's toggle and a phone's
// chat.permissions (item 3bq): the chat's mode or the refusal and the field it names.
func (s *Server) setChatPermissions(ctx context.Context, id, mode string) (int, string, string) {
	chat, ok := s.registry.Get(id)
	if !ok || chat.ReadOnlyHistory || s.runner == nil {
		return http.StatusNotFound, "chat not found", "session_id"
	}
	policy := permissionpolicy.Read()
	if policy.Locked || !policy.Permits(mode) || mode == permissionpolicy.Contained && !containedEnabled(policy) {
		return http.StatusBadRequest, "Permissions mode is unavailable or locked by policy", "permissions"
	}
	if mode == permissionpolicy.Contained {
		if err := runner.Check(ctx); err != nil {
			return http.StatusConflict, err.Error(), "permissions"
		}
	}
	s.runner.Gate().SetPermissions(chat, mode)
	return http.StatusOK, chat.Permissions(), ""
}

func (s *Server) repositories(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		repos, err := s.registry.Repositories()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "repository")
			return
		}
		writeJSON(w, http.StatusOK, repos)
	case http.MethodPost:
		var request struct {
			Path string `json:"path"`
		}
		if !decode(w, r, &request) {
			return
		}
		repo, err := s.registry.AddRepository(request.Path)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "repository")
			return
		}
		writeJSON(w, http.StatusOK, repo)
	case http.MethodDelete:
		var request struct {
			Path string `json:"path"`
		}
		if !decode(w, r, &request) {
			return
		}
		if err := s.registry.RemoveRepository(request.Path); err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "folder")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"removed": true})
	default:
		method(w)
	}
}

func (s *Server) folderPicker(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		Initial string `json:"initial"`
	}
	if !decode(w, r, &body) {
		return
	}
	path, err := nativeFolderPicker(strings.TrimSpace(body.Initial))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "folder")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": path})
}

func (s *Server) workspaces(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		method(w)
		return
	}
	if s.workspaceState == nil {
		writeJSON(w, http.StatusOK, []workspaceinfo.Entry{})
		return
	}
	writeJSON(w, http.StatusOK, s.knownFolders())
}

// A desktop Settings action creates one named child of the selected workspace.
func (s *Server) childFolder(w http.ResponseWriter, r *http.Request) {
	if pairedDeviceAuthenticated(r) {
		writeError(w, http.StatusForbidden, "Use desktop Settings", "folder")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		method(w)
		return
	}
	id := r.URL.Query().Get("session")
	store := s.chatState.storeSnapshot()
	if store == nil {
		writeError(w, 503, "Chat folders are unavailable", "folder")
		return
	}
	parent := store.Root()
	if id != "" {
		item, ok := s.registry.Get(id)
		if !ok {
			writeError(w, 404, "Chat no longer exists", "folder")
			return
		}
		parent = item.Snapshot().Workspace
	}
	if parent == "" || !filepath.IsAbs(parent) {
		writeError(w, 409, "Choose an available workspace", "folder")
		return
	}
	if r.Method == http.MethodGet {
		dir, err := os.Open(parent)
		if err != nil {
			writeError(w, 409, "Workspace is unavailable", "folder")
			return
		}
		defer dir.Close()
		var children []string
		for len(children) <= 100 {
			entries, readErr := dir.ReadDir(64)
			for _, entry := range entries {
				name := entry.Name()
				if !entry.IsDir() || strings.HasPrefix(name, ".") || chatstore.AppOwnedFolder(name) {
					continue
				}
				if id == "" {
					if _, err := os.Lstat(filepath.Join(parent, name, chatstore.MetadataFile)); !os.IsNotExist(err) {
						continue
					}
				}
				children = append(children, name)
				if len(children) > 100 {
					break
				}
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				writeError(w, 409, "Could not list child folders", "folder")
				return
			}
		}
		more := len(children) > 100
		if more {
			children = children[:100]
		}
		slices.Sort(children)
		writeJSON(w, 200, map[string]any{"parent": parent, "children": children, "more": more})
		return
	}
	var body struct{ Name, Parent string }
	if !decode(w, r, &body) {
		return
	}
	if parent != body.Parent {
		writeError(w, 409, "Workspace changed. Open Add folder again.", "folder")
		return
	}
	name := body.Name
	if name == "" || len(name) > 255 || name != strings.TrimSpace(name) || strings.TrimRight(name, ".") != name || !filepath.IsLocal(name) || filepath.Base(name) != name || strings.ContainsAny(name, `/\:*?"<>|`) || strings.IndexFunc(name, func(r rune) bool { return r < 32 }) >= 0 || chatstore.AppOwnedFolder(name) || (id == "" && strings.HasPrefix(name, ".")) {
		writeError(w, 400, "Enter one valid folder name", "folder")
		return
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		writeError(w, 409, "Workspace is unavailable", "folder")
		return
	}
	defer root.Close()
	if err := root.Mkdir(name, 0700); err != nil {
		if os.IsExist(err) {
			writeError(w, 409, "A file or folder already has that name", "folder")
		} else {
			writeError(w, 409, "Could not create the folder in this workspace", "folder")
		}
		return
	}
	writeJSON(w, 201, map[string]string{"path": filepath.Join(parent, name)})
}

func (s *Server) knownFolders() []workspaceinfo.Entry {
	entries := make([]workspaceinfo.Entry, 0)
	seen := map[string]bool{}
	scratch := filepath.Clean(filepath.Join(s.profileRoot(), "scratch"))
	chats := filepath.Clean(filepath.Join(s.profileRoot(), "chats"))
	for _, entry := range s.workspaceState.List() {
		clean := filepath.Clean(entry.Dir)
		if withinRoot(scratch, clean) || withinRoot(chats, clean) || entry.MemoryCount == 0 {
			continue
		}
		key := strings.ToLower(clean)
		seen[key] = true
		entries = append(entries, entry)
	}
	repos, _ := s.registry.Repositories()
	for _, repo := range repos {
		if strings.TrimSpace(repo.Path) == "" {
			continue
		}
		clean := filepath.Clean(repo.Path)
		key := strings.ToLower(clean)
		if !seen[key] {
			seen[key] = true
			entries = append(entries, workspaceinfo.Entry{Dir: clean})
		}
	}
	return entries
}

func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (s *Server) workspaceAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.workspaceState == nil {
		method(w)
		return
	}
	action := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/workspaces/"), "/")
	var body struct {
		Dir     string `json:"dir"`
		Confirm bool   `json:"confirm"`
	}
	if !decode(w, r, &body) {
		return
	}
	switch action {
	case "memory-clear":
		if !body.Confirm {
			writeError(w, http.StatusBadRequest, "memory clear requires confirmation", "confirm")
			return
		}
		if s.memoryState == nil {
			writeError(w, 500, "memory manager unavailable", "memory")
			return
		}
		if err := s.memoryState.Clear(body.Dir); err != nil {
			writeError(w, 500, err.Error(), "memory")
			return
		}
		s.registry.ClearWorkspaceMemory(body.Dir)
		for _, item := range s.registry.ListEntries() {
			if strings.EqualFold(filepath.Clean(item.Workspace), filepath.Clean(body.Dir)) {
				s.bus.Publish(events.New(events.MemoryCleared, item.ID, "", map[string]any{"dir": body.Dir}))
			}
		}
		writeJSON(w, 200, map[string]any{"dir": body.Dir, "cleared": true})
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) agentMemoryShared(w http.ResponseWriter, r *http.Request) {
	if s.memoryState == nil || (r.Method != http.MethodGet && r.Method != http.MethodPost) {
		method(w)
		return
	}
	if r.Method == http.MethodPost {
		var note memory.ShareableNote
		if !decode(w, r, &note) {
			return
		}
		if err := s.memoryState.MoveToShared(note); err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "memory")
			return
		}
	}
	if r.Method == http.MethodGet && r.URL.Query().Get("view") == "facts" {
		agentID := r.URL.Query().Get("agent_id")
		workspace := s.memoryViewFolder(agentID, r.URL.Query().Get("session_id"))
		facts, err := s.memoryState.Facts(agentID, workspace, true)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "memory")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"facts": facts, "notes": memory.ShareableFacts(agentID, facts)})
		return
	}
	notes, err := s.memoryState.ShareableNotes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "memory")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notes": notes})
}

func (s *Server) memoryViewFolder(agentID, sessionID string) string {
	if sessionID != "" && s.registry != nil {
		if item, ok := s.registry.Get(sessionID); ok && item.AgentIDCopy() == agentID {
			return item.MemoryFolder()
		}
	}
	return ""
}

func (s *Server) agentMemoryRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.memoryState == nil {
		method(w)
		return
	}
	var body struct {
		AgentID   string `json:"agent_id"`
		Note      string `json:"note"`
		Confirm   bool   `json:"confirm"`
		Reference string `json:"reference"`
		SessionID string `json:"session_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !body.Confirm || strings.TrimSpace(body.AgentID) == "" || (strings.TrimSpace(body.Note) == "" && body.Reference == "") {
		writeError(w, http.StatusBadRequest, "agent memory removal requires agent_id, note and confirmation", "memory")
		return
	}
	if body.Reference != "" {
		removed, err := s.memoryState.RemoveFact(body.AgentID, s.memoryViewFolder(body.AgentID, body.SessionID), body.Reference)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "memory")
			return
		}
		writeJSON(w, 200, map[string]any{"removed": removed, "already_absent": !removed})
		return
	}
	removed, err := s.memoryState.RemoveAgent(body.AgentID, body.Note)
	if err != nil {
		writeError(w, 500, err.Error(), "memory")
		return
	}
	// A retained session can still project a note after another session already
	// removed its durable line. Removal is idempotent: reconcile every live
	// projection even when the file is already clean.
	s.registry.RemoveAgentMemoryNote(body.AgentID, body.Note)
	if !removed {
		writeJSON(w, 200, map[string]any{"removed": false, "already_absent": true})
		return
	}
	writeJSON(w, 200, map[string]any{"removed": true})
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	tail := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	parts := strings.Split(strings.Trim(tail, "/"), "/")
	if len(parts) < 1 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]
	if len(parts) == 2 && parts[1] == "scheduled-text" && r.Method == http.MethodGet {
		messageID := r.URL.Query().Get("message_id")
		if s.writers == nil || !phoneChatID(id) || !phoneChatID(messageID) {
			http.NotFound(w, r)
			return
		}
		text, err := s.writers.ReadScheduledText(id, messageID)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"text": text})
		return
	}
	if len(parts) == 2 && parts[1] == "tool-result" && r.Method == http.MethodGet {
		entry, ok := s.retainedToolResult(id, r.URL.Query().Get("key"))
		if !ok {
			writeError(w, http.StatusNotFound, "tool result not found", "key")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"content": entry.Content, "delegate": entry.Result["delegate"]})
		return
	}
	if len(parts) == 2 && parts[1] == "history" && r.Method == http.MethodGet {
		writeReply(w, s.chatHistory(callerOf(r), id, r.URL.Query().Get("entry_key"), r.URL.Query().Get("before")))
		return
	}
	if len(parts) == 2 && parts[1] == "result-label" && r.Method == http.MethodPost {
		item, ok := s.registry.Get(id)
		if !ok {
			writeError(w, http.StatusNotFound, "session not found", "session_id")
			return
		}
		if item.ReadOnlyHistory {
			writeError(w, http.StatusConflict, "read-only history", "session_id")
			return
		}
		var body struct {
			Label string `json:"label"`
			RunID string `json:"run_id"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.Label != "productive" && body.Label != "stuck" && body.Label != "mixed" {
			writeError(w, http.StatusBadRequest, "label must be productive, stuck, or mixed", "label")
			return
		}
		run := item.Snapshot().Run
		if run.Status == "running" || run.Status == "queued" || run.Status == "stopping" || run.LastStopReason == "" {
			writeError(w, http.StatusConflict, "a completed run is required", "session_id")
			return
		}
		if body.RunID == "" || body.RunID != run.LastRunID {
			writeError(w, http.StatusConflict, "the completed run has changed", "run_id")
			return
		}
		run.ResultLabel = body.Label
		item.SetRun(run)
		s.bus.Publish(events.New(events.RunLabeled, id, body.RunID, map[string]any{"label": body.Label}))
		writeJSON(w, http.StatusOK, map[string]any{"session_id": id, "run_id": body.RunID, "label": body.Label})
		return
	}
	// item 3by: the chat's thinking level; empty returns it to the agent's setting
	if len(parts) == 2 && parts[1] == "thinking" && r.Method == http.MethodPost {
		chat, ok := s.registry.Get(id)
		if !ok || chat.ReadOnlyHistory {
			writeError(w, http.StatusNotFound, "chat not found", "session_id")
			return
		}
		var body struct {
			Level string `json:"level"`
		}
		if !decode(w, r, &body) {
			return
		}
		var levels []string
		s.mu.RLock()
		if s.cfg != nil {
			if connection, found := s.cfg.Connection(chat.Snapshot().ConnectionID); found {
				levels = connection.ThinkingLevels()
			}
		}
		s.mu.RUnlock()
		if body.Level != "" && !slices.Contains(levels, body.Level) {
			writeError(w, http.StatusBadRequest, "This chat's model does not offer that thinking level", "level")
			return
		}
		chat.SetThinking(body.Level)
		s.bus.Publish(events.New(events.SessionUpdated, id, "", map[string]any{"session_id": id, "thinking": body.Level}))
		writeJSON(w, http.StatusOK, map[string]string{"thinking": body.Level})
		return
	}
	if len(parts) == 2 && parts[1] == "permissions" && r.Method == http.MethodPost {
		if pairedDeviceAuthenticated(r) || s.operatorOwnedRequest(r) != nil {
			writeError(w, http.StatusForbidden, "The agent cannot change its own chat's permissions", "session_id")
			return
		}
		var body struct {
			Permissions string `json:"permissions"`
		}
		if _, ok := s.registry.Get(id); ok && !decode(w, r, &body) {
			return
		}
		status, answer, field := s.setChatPermissions(r.Context(), id, body.Permissions)
		if status != http.StatusOK {
			writeError(w, status, answer, field)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"permissions": answer})
		return
	}
	if len(parts) == 3 && parts[1] == "grants" && parts[2] == "revoke" && r.Method == http.MethodPost {
		if err := s.operatorOwnedRequest(r); err != nil {
			writeError(w, http.StatusForbidden, "Chat approvals can be revoked only by the verified local process of the user", "session_id")
			return
		}
		chat, ok := s.registry.Get(id)
		if !ok {
			writeError(w, http.StatusNotFound, "session not found", "session_id")
			return
		}
		if s.runner != nil {
			s.runner.RevokeChatGrants(chat)
		}
		writeJSON(w, http.StatusOK, map[string]any{"session_id": id, "revoked": true})
		return
	}
	if len(parts) == 3 && parts[1] == "messages" && parts[2] == "drop-last" && r.Method == http.MethodPost {
		message, err := s.registry.DropLastMessage(id)
		if err != nil {
			status := http.StatusConflict
			if strings.Contains(err.Error(), "not found") {
				status = http.StatusNotFound
			}
			writeError(w, status, err.Error(), "session")
			return
		}
		if item, ok := s.registry.Get(id); ok && s.runner != nil {
			s.runner.PublishBudget(r.Context(), item)
		}
		writeJSON(w, http.StatusOK, map[string]any{"message_id": message.ID, "role": message.Role})
		return
	}
	if len(parts) == 2 && parts[1] == "reset" && r.Method == http.MethodPost {
		if s.scheduler != nil && s.scheduler.Active(id) {
			if r.URL.Query().Get("force") != "1" {
				writeError(w, 409, "session is running", "session_id")
				return
			}
			s.scheduler.Stop(id, false)
			deadline := time.Now().Add(2 * time.Second)
			for s.scheduler.Active(id) && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
		}
		path, err := s.registry.Reset(id)
		if err != nil {
			writeError(w, 409, err.Error(), "session")
			return
		}
		if item, ok := s.registry.Get(id); ok && s.runner != nil {
			s.runner.PublishBudget(r.Context(), item)
		}
		writeJSON(w, 200, map[string]string{"log_path": path})
		return
	}
	if len(parts) == 2 && parts[1] == "reopen" && r.Method == http.MethodPost {
		writeReply(w, s.reopenChat(id))
		return
	}
	if len(parts) == 2 && parts[1] == "report" {
		http.NotFound(w, r)
		return
	}
	if len(parts) == 2 && parts[1] == "rebind" && r.Method == http.MethodPost {
		item, ok := s.registry.Get(id)
		if !ok {
			writeError(w, http.StatusNotFound, "session not found", "session")
			return
		}
		snapshot := item.Snapshot()
		if snapshot.ReadOnlyHistory {
			writeError(w, http.StatusConflict, "read-only history", "session_id")
			return
		}
		if _, exists := s.Connection(snapshot.ConnectionID); exists {
			writeError(w, http.StatusConflict, "session connection is not missing", "connection_id")
			return
		}
		target := ""
		s.mu.RLock()
		for _, connection := range s.cfg.Connections {
			if connection.Label == snapshot.BConnection {
				target = connection.ID
				break
			}
		}
		s.mu.RUnlock()
		if target == "" {
			writeError(w, http.StatusNotFound, "no connection named "+snapshot.BConnection, "connection_id")
			return
		}
		if err := s.registry.RebindConnection(id, target); err != nil {
			writeError(w, http.StatusConflict, err.Error(), "connection_id")
			return
		}
		updated, _ := s.registry.Get(id)
		writeJSON(w, http.StatusOK, map[string]any{"session": updated.Snapshot()})
		return
	}
	// close and delete are distinct HTTP acts. Closing keeps
	// the retained chat and only removes it from the open tab set; reopening is
	// the existing inverse above. Permanent deletion remains DELETE below and
	// refuses an open chat.
	if len(parts) == 2 && parts[1] == "close" && r.Method == http.MethodPost {
		writeReply(w, s.closeChat(id))
		return
	}
	if len(parts) != 1 {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodPost:
		pageOp(w, r, func(c caller, body chatChange) reply { return s.changeChat(c, id, body) })
	case http.MethodDelete:
		writeReply(w, s.removeChat(id))
	default:
		method(w)
	}
}

// chatHistory is one page of a chat's history. entryKey (the page's only) and before are
// the page's query words; before is a count of entries.
func (s *Server) chatHistory(c caller, id, entryKey, rawBefore string) reply {
	var value projection.Snapshot
	var ok bool
	if s.replay != nil {
		value, ok = s.replay.Sessions[id]
	} else if s.projector != nil {
		from := "pc"
		if c.paired {
			from = "phone"
		}
		value, _, ok = s.openChatTimed(id, from)
	}
	if !ok {
		return errorReply(http.StatusNotFound, "session not found", "session_id")
	}
	before := len(value.Chat)
	if entryKey != "" && !c.paired {
		at := slices.IndexFunc(value.Chat, func(entry projection.ChatEntry) bool { return entry.Key == entryKey })
		if at < 0 {
			return errorReply(http.StatusNotFound, "message is no longer in chat history", "entry_key")
		}
		before = min(before, max(0, at-12)+firstScreenEntries)
	} else if rawBefore != "" {
		parsed, err := strconv.Atoi(rawBefore)
		if err != nil || parsed < 0 || parsed > before {
			return errorReply(http.StatusBadRequest, "before is outside this chat", "before")
		}
		before = parsed
	}
	start := max(0, before-firstScreenEntries)
	chat := value.Chat[start:before]
	if c.paired {
		chat, _ = phoneStatusSlice(chat, phoneStatusEntry)
	} else {
		chat = toolRowSummaries(chat)
	}
	return jsonReply(http.StatusOK, map[string]any{
		"session_id": id, "start": start, "before": before, "total": len(value.Chat),
		"chat": chat,
	})
}

func (s *Server) reopenChat(id string) reply {
	if err := s.registry.Reopen(id); err != nil {
		status := http.StatusConflict
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		return errorReply(status, err.Error(), "session")
	}
	return jsonReply(http.StatusOK, map[string]string{"session_id": id})
}

func (s *Server) closeChat(id string) reply {
	if err := s.registry.Close(id); err != nil {
		status := http.StatusConflict
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		return errorReply(status, err.Error(), "session")
	}
	if s.runner != nil {
		s.runner.LapseSessionGrants(id)
	}
	return jsonReply(http.StatusOK, map[string]string{"session_id": id})
}

type chatChange struct {
	Label        *string `json:"label"`
	AgentID      *string `json:"agent_id"`
	ConnectionID *string `json:"connection_id"`
	Notify       *string `json:"notify"`
	// item 345: "Model for this chat" — a connection id, or "agent-default"
	Model *string `json:"model"`
}

func (s *Server) changeChat(c caller, id string, body chatChange) reply {
	if body.Label == nil && body.AgentID == nil && body.ConnectionID == nil && body.Notify == nil && body.Model == nil {
		return errorReply(400, "label, agent_id, connection_id, model, or notify is required", "session")
	}
	if body.Model != nil {
		pending, err := s.registry.SetChatModel(id, *body.Model)
		if err != nil {
			status, field := http.StatusBadRequest, "model"
			if strings.Contains(err.Error(), "session not found") {
				status, field = http.StatusNotFound, "session"
			} else if strings.Contains(err.Error(), "closed") || strings.Contains(err.Error(), "read-only") {
				status, field = http.StatusConflict, "session"
			}
			return errorReply(status, err.Error(), field)
		}
		if pending {
			return jsonReply(http.StatusAccepted, map[string]any{"status": "pending", "model": *body.Model})
		}
	}
	if body.Notify != nil {
		manager, ok := s.notifications.(chatNotificationManager)
		if !ok {
			return errorReply(http.StatusConflict, "notification runtime is unavailable", "notify")
		}
		if err := manager.SetChatMode(id, *body.Notify); err != nil {
			return errorReply(http.StatusBadRequest, err.Error(), "notify")
		}
	}
	if body.AgentID != nil {
		if item, ok := s.registry.Get(id); ok && item.IsRunning() {
			s.setOrQueueSessionAgent(id, *body.AgentID)
			return jsonReply(http.StatusAccepted, map[string]any{"status": "pending", "agent_id": *body.AgentID})
		}
		if err := s.registry.SetAgent(id, *body.AgentID); err != nil {
			status := http.StatusBadRequest
			field := "agent_id"
			if strings.Contains(err.Error(), "not found") {
				status, field = http.StatusNotFound, "session"
			} else if strings.Contains(err.Error(), "running") || strings.Contains(err.Error(), "closed") {
				status, field = http.StatusConflict, "session"
			}
			return errorReply(status, err.Error(), field)
		}
	}
	if body.ConnectionID != nil {
		if item, ok := s.registry.Get(id); ok && item.IsRunning() {
			if runnable, reason := s.registry.ConnectionRunnable(*body.ConnectionID); !runnable {
				return errorReply(http.StatusBadRequest, reason, "connection_id")
			}
			s.setOrQueueSessionConnection(id, *body.ConnectionID)
			return jsonReply(http.StatusAccepted, map[string]any{"status": "pending", "connection_id": *body.ConnectionID})
		}
		if err := s.registry.SetConnection(id, *body.ConnectionID); err != nil {
			status := http.StatusBadRequest
			field := "connection_id"
			if strings.Contains(err.Error(), "session not found") {
				status, field = http.StatusNotFound, "session"
			} else if strings.Contains(err.Error(), "running") || strings.Contains(err.Error(), "closed") {
				status, field = http.StatusConflict, "session"
			}
			return errorReply(status, err.Error(), field)
		}
	}
	if body.Label != nil {
		item, stored := s.registry.Get(id)
		if err := s.registry.Rename(id, *body.Label); err != nil {
			status := http.StatusNotFound
			if strings.Contains(err.Error(), "closed") {
				status = http.StatusConflict
			}
			return errorReply(status, err.Error(), "session")
		}
		if stored && item.Snapshot().Scratch {
			if _, err := s.renameStoredChat(id, *body.Label); err != nil {
				log.Printf("chat rename: label changed; stored folder kept its name: %v", err)
			} else if entries, err := s.chatState.storeSnapshot().Scan(); err == nil {
				s.registry.ReconcileChatHomes(entries)
			}
		}
	}
	item, ok := s.registry.Get(id)
	if !ok {
		return errorReply(404, "session not found", "session")
	}
	if (body.AgentID != nil || body.ConnectionID != nil) && s.runner != nil {
		s.runner.PublishBudget(c.ctx, item)
	}
	return jsonReply(200, map[string]any{"session": item.Snapshot()})
}

func (s *Server) removeChat(id string) reply {
	item, ok := s.registry.Get(id)
	if !ok {
		return errorReply(http.StatusNotFound, "session not found", "session")
	}
	// DELETE ON AN OPEN OR RUNNING CHAT IS ONE ACT. "if its live chat
	// you close the chat then delete it": a running run is stopped, the chat is
	// closed, and then it is deleted.
	if s.schedules != nil && s.scheduler != nil {
		s.scheduler.CancelOwnedSchedules(id)
	}
	if item.IsRunning() && s.scheduler != nil {
		s.scheduler.Stop(id, false)
	}
	if !item.Snapshot().Closed {
		if err := s.registry.Close(id); err != nil {
			return errorReply(http.StatusConflict, err.Error(), "session")
		}
	}
	// as 2py changed it: the journal, the scratch folder, its
	// attachments, its history entry and its tab go, and no copy is written;
	// what the chat produced elsewhere - memory notes and files written
	// into a repository - is not the chat and stays.
	inventory, warnings, err := s.deleteChat(item)
	if err != nil {
		return errorReply(http.StatusConflict, err.Error(), "session")
	}
	return jsonReply(200, map[string]any{"session_id": id, "inventory": inventory, "message": chatDeletionMessage(1, warnings)})
}

func (s *Server) deleteChat(item *session.Session) (events.SessionInventory, []string, error) {
	s.chatDeleteMu.Lock()
	defer s.chatDeleteMu.Unlock()
	id := item.ID
	workspace, scratch := item.WorkspaceLocation()
	captureWorkspace := workspace
	root := filepath.Join(s.profileRoot(), "chats")
	if !scratch {
		if entry, found, _ := chatstore.New(root).Find(id); found {
			workspace, scratch = entry.Path, true
		}
	}
	var finishFolder func() error
	var folderErr error
	if scratch && withinRoot(root, workspace) && !s.sharedChatFolder(workspace, id) {
		finishFolder, folderErr = chatstore.New(root).PrepareFolderDeletion(workspace, id, item.CreatedAt)
	}
	if s.runner != nil {
		s.runner.LapseSessionGrants(id)
	}
	// DELETE DELETES. No export is written; what was said is gone, and
	// every client — the paired phone included — is told so it drops its copy.
	var inventory events.SessionInventory
	remove := func() error {
		var err error
		inventory, err = s.registry.Delete(id)
		return err
	}
	var err error
	if s.schedules == nil {
		err = remove()
	} else {
		err = s.schedules.DeleteOwner(scheduleOwner(item), remove)
	}
	if err != nil {
		return inventory, nil, err
	}
	if s.projector != nil {
		s.projector.Delete(id)
	}
	s.bus.Publish(events.New(events.ChatDeleted, "", "", map[string]any{"session_id": id}))
	var warnings []string
	if finishFolder == nil || captureWorkspace != workspace {
		if err := removeCaptureCopies(captureWorkspace, captureCopyOwner(id, item.CreatedAt.UTC().Format(time.RFC3339Nano))); err != nil {
			warnings = append(warnings, "capture copies could not be removed")
		}
	}
	if s.fileUndo != nil {
		if err := s.fileUndo.DeleteChat(id); err != nil {
			log.Printf("chat undo cleanup failed: %v", err)
			warnings = append(warnings, "undo data could not be removed")
		}
	}
	if finishFolder != nil {
		folderErr = finishFolder()
	}
	if folderErr != nil {
		name, _ := filepath.Rel(root, workspace)
		reason := "could not be removed"
		if runtime.GOOS == "windows" && (errors.Is(folderErr, syscall.Errno(32)) || errors.Is(folderErr, syscall.Errno(33))) {
			reason = "in use by another program"
		} else if os.IsPermission(folderErr) {
			reason = "permission denied"
		}
		log.Printf("chat folder cleanup failed: %v", folderErr)
		warnings = append(warnings, fmt.Sprintf("Folder %q left on disk: %s", filepath.ToSlash(name), reason))
	}
	return inventory, warnings, nil
}

func (s *Server) sharedChatFolder(workspace, id string) bool {
	root, _ := filepath.EvalSymlinks(workspace)
	for _, entry := range s.registry.ListEntries() {
		if entry.ID == id {
			continue
		}
		if withinRoot(workspace, entry.Workspace) {
			return true
		}
		if other, err := filepath.EvalSymlinks(entry.Workspace); err == nil && root != "" && withinRoot(root, other) {
			return true
		}
	}
	return false
}

func chatDeletionMessage(count int, warnings []string) string {
	unit := "chats"
	if count == 1 {
		unit = "chat"
	}
	return strings.Join(append([]string{fmt.Sprintf("Deleted %d %s", count, unit)}, warnings...), " · ")
}

func (s *Server) DeleteChatHeadless(id string) error {
	item, ok := s.registry.Get(id)
	if !ok {
		return nil
	}
	if !item.IsClosed() {
		if err := s.registry.Close(id); err != nil {
			return err
		}
	}
	if _, _, err := s.deleteChat(item); err != nil {
		return err
	}
	return nil
}

// RetireScheduledChat preserves the finished run's workspace under the job chat
// before removing its separate journal and list entry.
func (s *Server) RetireScheduledChat(runID, jobID string) error {
	run, runFound := s.registry.Get(runID)
	job, jobFound := s.registry.Get(jobID)
	if !runFound || !jobFound || run == job || run.Origin != "scheduled" || job.Origin != "scheduled" || run.IsRunning() {
		return fmt.Errorf("scheduled chat workspace unavailable")
	}
	from, fromScratch := run.WorkspaceLocation()
	to, toScratch := job.WorkspaceLocation()
	root, rootErr := filepath.EvalSymlinks(filepath.Join(s.profileRoot(), "chats"))
	source, fromErr := filepath.EvalSymlinks(from)
	destination, toErr := filepath.EvalSymlinks(to)
	if err := errors.Join(rootErr, fromErr, toErr); err != nil {
		return err
	}
	if !fromScratch || !toScratch || source == root || destination == root ||
		!withinRoot(root, source) || !withinRoot(root, destination) ||
		withinRoot(source, destination) || withinRoot(destination, source) {
		return fmt.Errorf("scheduled workspaces must be separate scratch folders")
	}
	runMetadata, runErr := chatstore.ReadMetadata(source)
	jobMetadata, jobErr := chatstore.ReadMetadata(destination)
	if err := errors.Join(runErr, jobErr); err != nil {
		return err
	}
	if runMetadata.ID != runID || jobMetadata.ID != jobID {
		return fmt.Errorf("scheduled workspace identity changed")
	}
	files, err := os.Open(source)
	if err != nil {
		return err
	}
	names, readErr := files.Readdirnames(2)
	closeErr := files.Close()
	if readErr != nil && readErr != io.EOF {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	if len(names) == 1 && names[0] == chatstore.MetadataFile {
		return s.DeleteChatHeadless(runID)
	}
	folder, err := os.MkdirTemp(destination, "run-")
	if err != nil {
		return err
	}
	moved := filepath.Join(folder, "workspace")
	if err := os.Rename(source, moved); err != nil {
		_ = os.Remove(folder)
		return err
	}
	if err := s.DeleteChatHeadless(runID); err != nil {
		return errors.Join(err, os.Rename(moved, source))
	}
	// The folder is now run output inside the job workspace.
	if err := os.Remove(filepath.Join(moved, chatstore.MetadataFile)); err != nil && !os.IsNotExist(err) {
		log.Printf("scheduled workspace metadata cleanup: %v", err)
	}
	return nil
}
