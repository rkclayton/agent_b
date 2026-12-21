package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"harness/internal/chatstore"
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
)

type chatSearchMatch struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Line      string `json:"line"`
	MessageID string `json:"message_id"`
	EntryKey  string `json:"entry_key,omitempty"`
	Archived  bool   `json:"archived"`
	activity  time.Time
}

func (s *Server) chatSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		method(w)
		return
	}
	writeReply(w, s.searchChats(callerOf(r), r.URL.Query().Get("q")))
}

func (s *Server) searchChats(c caller, query string) reply {
	query = strings.TrimSpace(query)
	answer := struct {
		Matches []chatSearchMatch `json:"matches"`
	}{Matches: []chatSearchMatch{}}
	if len([]rune(query)) < 2 || s.writers == nil || s.chatState.storeSnapshot() == nil {
		return jsonReply(200, answer)
	}
	entries, err := s.chatState.storeSnapshot().Scan()
	if err != nil {
		return chatActionError(c, 500, err)
	}
	for _, entry := range entries {
		message, found, searchErr := s.writers.SearchChatMessage(entry.Metadata.ID, query)
		if os.IsNotExist(searchErr) {
			continue
		}
		if searchErr != nil {
			return chatActionError(c, 500, searchErr)
		}
		if found && message.RetainedRow {
			// A candidate in an interrupted event or old seed is only a hit if
			// its visible transcript still contains the passage.
			path := filepath.Join(s.writers.ChatDir(), entry.Metadata.ID+".jsonl")
			view, err := projection.ProjectFileState(path, 0)
			if err != nil {
				return chatActionError(c, 500, err)
			}
			found = false
			for _, row := range view.Chat {
				if (row.Type == "agent" || row.Type == "user") && row.Key != "" && strings.Contains(strings.ToLower(row.Text), strings.ToLower(query)) {
					message.Content, message.EntryKey = row.Text, row.Key
					found = true
					break
				}
			}
		}
		if !found {
			continue
		}
		activity := entry.Metadata.LastActivity
		if activity.IsZero() {
			activity = entry.Metadata.Created
		}
		match := chatSearchMatch{ID: entry.Metadata.ID, Name: entry.Metadata.Label, Line: chatMatchLine(message.Content, query), MessageID: message.ID, Archived: !entry.Metadata.ArchivedAt.IsZero(), activity: activity}
		if !c.paired {
			match.EntryKey = projection.ChatMessageEntryKey(message)
		}
		answer.Matches = append(answer.Matches, match)
	}
	sort.SliceStable(answer.Matches, func(i, j int) bool { return answer.Matches[i].activity.After(answer.Matches[j].activity) })
	if len(answer.Matches) > 50 {
		answer.Matches = answer.Matches[:50]
	}
	return jsonReply(200, answer)
}

func chatMatchLine(content, query string) string {
	text := []rune(strings.Map(func(value rune) rune {
		if value == '\r' || value == '\n' || value == '\t' {
			return ' '
		}
		return value
	}, content))
	needle := []rune(strings.ToLower(strings.TrimSpace(query)))
	lower := []rune(strings.ToLower(string(text)))
	index := 0
	for ; index+len(needle) <= len(lower); index++ {
		if string(lower[index:index+len(needle)]) == string(needle) {
			break
		}
	}
	start := index - 48
	if start < 0 {
		start = 0
	}
	end := start + 120
	if end > len(text) {
		end = len(text)
		start = end - 120
		if start < 0 {
			start = 0
		}
	}
	line := string(text[start:end])
	if start > 0 {
		line = "…" + string([]rune(line)[1:])
	}
	if end < len(text) {
		trimmed := []rune(line)
		line = string(trimmed[:len(trimmed)-1]) + "…"
	}
	return line
}

func (s *Server) chatTree(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if pairedDeviceAuthenticated(r) {
			writeReply(w, s.phoneArchivedChats())
		} else {
			writeReply(w, s.chatTreeReply())
		}
		return
	}
	pageOp(w, r, s.chatTreeAction)
}

type chatTreeInput struct {
	Action, Parent, Path, Name, ID, Folder string
	Pinned                                 bool
	Category, From, To, Workspace          string // item 346: category actions

}

func (s *Server) chatTreeAction(c caller, body chatTreeInput) reply {
	defer s.chatState.lockForMutation()()
	store := s.chatState.storeSnapshot()
	var err error
	var changed map[string]any
	var affected []string
	switch body.Action {
	case "add":
		var destination string
		destination, err = store.AddFolder(body.Parent, body.Name)
		if err == nil {
			affected = []string{destination}
			changed = map[string]any{"operation": "add", "path": s.relativeChatPath(destination)}
		}
	case "rename":
		var destination string
		if !filepath.IsLocal(body.Path) || filepath.Clean(body.Path) == "." {
			return chatActionError(c, 400, fmt.Errorf("invalid folder"))
		}
		resume := s.chatState.pauseMutation("", filepath.Join(store.Root(), body.Path))
		destination, err = store.RenameFolder(body.Path, body.Name)
		resume()
		if err == nil {
			affected = []string{filepath.Join(store.Root(), body.Path), destination}
			changed = map[string]any{"operation": "rename", "path": filepath.ToSlash(filepath.Clean(body.Path)), "value": s.relativeChatPath(destination)}
		}
	case "delete":
		if !filepath.IsLocal(body.Path) || filepath.Clean(body.Path) == "." {
			return chatActionError(c, 400, fmt.Errorf("invalid folder"))
		}
		resume := s.chatState.pauseMutation("", filepath.Join(store.Root(), body.Path))
		err = store.DeleteFolder(body.Path)
		resume()
		if err == nil {
			affected = []string{filepath.Join(store.Root(), body.Path)}
			changed = map[string]any{"operation": "delete", "path": filepath.ToSlash(filepath.Clean(body.Path))}
		}
	case "move":
		var destination string
		paired := c.paired
		if paired {
			if store == nil {
				return errorReply(http.StatusBadRequest, "chat_folder_invalid", "folder")
			}
			if _, err = store.ExistingFolder(body.Folder); err != nil {
				return errorReply(http.StatusBadRequest, "chat_folder_invalid", "folder")
			}
		}
		resume := s.chatState.pauseMutation(body.ID)
		if paired {
			destination, err = s.registry.MoveIdleChatHome(body.ID, func() (string, error) {
				if _, err := store.ExistingFolder(body.Folder); err != nil {
					return "", err
				}
				return store.Move(body.ID, body.Folder)
			})
		} else {
			destination, err = store.Move(body.ID, body.Folder)
		}
		resume()
		if paired && err != nil {
			return pairedChatMoveError(err)
		}
		if err == nil {
			affected = []string{destination}
			changed = map[string]any{"operation": "move", "session_id": body.ID, "folder": s.relativeChatPath(filepath.Dir(destination))}
		}
	case "pin":
		// item 346: Pinned is a category; the phone's pin keeps working through it
		assignment := chatstore.Assignment{Chat: body.ID, ChatWorkspace: s.chatWorkspaceKey(body.ID)}
		if body.Pinned {
			assignment.To = chatstore.PinnedCategory
		} else {
			assignment.From = chatstore.PinnedCategory
		}
		_, err = store.Categories().Assign(assignment)
	case "category-create", "category-rename", "category-delete", "category-assign":
		changed, err = s.chatCategoryAction(store, body.Action, body.Category, body.Name, body.ID, body.Workspace, body.From, body.To)
	case "archive", "restore":
		var external []chatstore.Metadata
		if body.Action == "archive" {
			if item, found := s.registry.Get(body.ID); found {
				row := item.Snapshot()
				if !row.Scratch && row.Role == "b" {
					external = append(external, chatstore.Metadata{ID: row.ID, Label: row.Label, Created: item.CreatedAt.UTC()})
				}
			}
		}
		var path string
		path, err = store.SetArchivedPath(body.ID, body.Action == "archive", external...)
		affected = []string{path}
		if err == nil {
			changed = map[string]any{"operation": body.Action, "session_id": body.ID}
		}
	default:
		return errorReply(400, "unknown chat tree action", "action")
	}
	if err != nil {
		return chatActionError(c, http.StatusConflict, err)
	}
	if len(affected) > 0 {
		s.chatState.refreshMutation(body.ID, affected...)
	}
	if changed != nil {
		s.bus.Publish(events.New(events.ChatListPatch, "", "", changed))
	}
	if c.paired {
		if body.Action == "move" {
			return jsonReply(http.StatusOK, map[string]any{"session_id": body.ID, "folder": changed["folder"]})
		}
		return jsonReply(http.StatusOK, map[string]any{"session_id": body.ID, "archived": body.Action == "archive"})
	}
	return s.chatTreeReply()
}

func writePairedChatMoveError(w http.ResponseWriter, err error) {
	writeReply(w, pairedChatMoveError(err))
}

func pairedChatMoveError(err error) reply {
	switch {
	case errors.Is(err, chatstore.ErrChatFolder):
		return errorReply(http.StatusBadRequest, "chat_folder_invalid", "folder")
	case errors.Is(err, session.ErrChatMoveMissing), errors.Is(err, chatstore.ErrChatNotFound):
		return errorReply(http.StatusNotFound, "chat_not_found", "session_id")
	case errors.Is(err, session.ErrChatMoveScope):
		return errorReply(http.StatusForbidden, "chat_scope_required", "session_id")
	case errors.Is(err, session.ErrChatMoveBusy):
		return errorReply(http.StatusConflict, "chat_busy", "session_id")
	default:
		return errorReply(http.StatusConflict, "chat_move_failed", "chats")
	}
}

func chatActionError(c caller, status int, err error) reply {
	if c.paired {
		return errorReply(status, "could not complete the chat action", "chats")
	}
	return errorReply(status, err.Error(), "chats")
}

func (s *Server) relativeChatPath(path string) string {
	relative, err := filepath.Rel(s.chatState.storeSnapshot().Root(), path)
	if err != nil || relative == "." {
		return ""
	}
	return filepath.ToSlash(relative)
}

func (s *Server) renameStoredChat(id, label string) (string, error) {
	defer s.chatState.lockForMutation()()
	resume := s.chatState.pauseMutation(id)
	path, err := s.chatState.storeSnapshot().Rename(id, label)
	resume()
	if err == nil {
		s.chatState.refreshMutation(id, path)
	}
	return path, err
}

func (s *Server) chatFolders() ([]string, error) {
	folders := []string{}
	store := s.chatState.storeSnapshot()
	if store == nil {
		return folders, nil
	}
	if folders, ok := s.chatState.cachedFolders(); ok {
		return folders, nil
	}
	root := store.Root()
	err := filepath.WalkDir(root, func(path string, item fs.DirEntry, walkErr error) error {
		if os.IsNotExist(walkErr) {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if !item.IsDir() || path == root {
			return nil
		}
		if _, err := os.Stat(filepath.Join(path, chatstore.MetadataFile)); err == nil {
			return filepath.SkipDir
		}
		// saved tool results are stored here too; they are not chat folders,
		// so the sidebar, View all and every folder picker leave them out.
		relative := s.relativeChatPath(path)
		if chatstore.AppOwnedFolder(relative) {
			return filepath.SkipDir
		}
		folders = append(folders, relative)
		return nil
	})
	return folders, err
}

func (s *Server) decorateChatList(sessions map[string]projection.Snapshot) []string {
	s.decorateSchedules(sessions)
	folders, _ := s.chatFolders()
	store := s.chatState.storeSnapshot()
	if store == nil {
		return folders
	}
	entries, err := s.chatState.cachedEntries()
	if err != nil {
		return folders
	}
	for _, entry := range entries {
		if value, found := sessions[entry.Metadata.ID]; found {
			sessions[entry.Metadata.ID] = s.decorateChatRow(value, entry)
		}
	}
	return folders
}

func (s *Server) omitArchivedChats(sessions map[string]projection.Snapshot) {
	for id := range s.archivedChatIDs() {
		delete(sessions, id)
	}
}

func (s *Server) archivedChatIDs() map[string]bool {
	ids := map[string]bool{}
	store := s.chatState.storeSnapshot()
	if store == nil {
		return ids
	}
	entries, err := s.chatState.cachedEntries()
	if err != nil {
		return ids
	}
	for _, entry := range entries {
		if !entry.Metadata.ArchivedAt.IsZero() {
			ids[entry.Metadata.ID] = true
		}
	}
	return ids
}

// decorateChatRow gives one chat its list row's folder and last activity.
func (s *Server) decorateChatRow(value projection.Snapshot, entry chatstore.Entry) projection.Snapshot {
	value.Folder = s.relativeChatPath(filepath.Dir(entry.Path))
	value.LastActivity = latestChatActivity(value)
	if value.LastActivity == "" {
		activity := entry.Metadata.LastActivity
		if !activity.IsZero() {
			value.LastActivity = activity.UTC().Format(time.RFC3339Nano)
		}
	}
	return value
}

func latestChatActivity(value projection.Snapshot) string {
	if value.ListActivity != "" {
		return value.ListActivity
	}
	if value.LastActivity != "" {
		return value.LastActivity
	}
	for index := len(value.Timeline) - 1; index >= 0; index-- {
		if activity := turnActivity(value.Timeline[index]); activity != "" {
			return activity
		}
	}
	return ""
}

func latestTurnActivityPatch(value projection.Snapshot, patch projection.Patch) string {
	changed := false
	for _, operation := range patch.Operations {
		if operation.Path == "/messages" {
			changed = true
			break
		}
	}
	if !changed || len(value.Timeline) == 0 {
		return ""
	}
	return turnActivity(value.Timeline[len(value.Timeline)-1])
}

func turnActivity(event events.Event) string {
	if event.Type != events.MessageAppended {
		return ""
	}
	var data struct {
		Message events.Message `json:"message"`
	}
	encoded, _ := json.Marshal(event.Data)
	if json.Unmarshal(encoded, &data) == nil && (data.Message.Role == "user" || data.Message.Role == "assistant") {
		return event.TS
	}
	return ""
}

func (s *Server) phoneArchivedChats() reply {
	chats := []map[string]string{}
	projector, _ := s.projectionView()
	if store := s.chatState.storeSnapshot(); store != nil {
		entries, err := s.chatState.cachedEntries()
		if err != nil {
			return errorReply(http.StatusInternalServerError, "could not list archived chats", "chats")
		}
		for _, entry := range entries {
			if entry.Metadata.ArchivedAt.IsZero() {
				continue
			}
			activity := entry.Metadata.LastActivity
			if activity.IsZero() {
				activity = entry.Metadata.Created
			}
			var lastSaid string
			if projector != nil {
				row, _ := projector.CurrentChat(entry.Metadata.ID, false)
				lastSaid = row.LastSaid
			}
			chats = append(chats, map[string]string{"id": entry.Metadata.ID, "name": entry.Metadata.Label, "last_activity": activity.UTC().Format(time.RFC3339Nano), "last_said": lastSaid})
		}
	}
	return jsonReply(http.StatusOK, map[string]any{"chats": chats})
}

func (s *Server) chatTreeReply() reply {
	// Replay has projected sessions but deliberately has no writable chat store.
	// Settings still asks for the global chat tree, so answer with the honest
	// empty filesystem view instead of dereferencing the absent store.
	store := s.chatState.storeSnapshot()
	if store == nil {
		return jsonReply(http.StatusOK, map[string]any{"root": "", "folders": []string{}, "chats": []map[string]string{}})
	}
	root := store.Root()
	entries, err := s.chatState.cachedEntries()
	if err != nil {
		return errorReply(500, err.Error(), "chats")
	}
	folders, _ := s.chatFolders()
	chats := make([]map[string]any, 0, len(entries))
	live := make(map[string]bool)
	sessions := s.registry.ListEntries()
	for _, item := range sessions {
		live[item.ID] = true
	}
	for _, entry := range entries {
		if !live[entry.Metadata.ID] {
			continue
		}
		rel, _ := filepath.Rel(root, entry.Path)
		activity := entry.Metadata.LastActivity
		if activity.IsZero() {
			activity = entry.Metadata.Created
		}
		name, lastActivity := entry.Metadata.Label, activity.UTC().Format(time.RFC3339Nano)
		if s.projector != nil {
			if current, ok := s.projector.CurrentChat(entry.Metadata.ID, false); ok {
				if current.Label != "" {
					name = current.Label
				}
				if stamp := latestChatActivity(current); stamp != "" {
					lastActivity = stamp
				}
			}
		}
		chats = append(chats, map[string]any{"id": entry.Metadata.ID, "name": name, "folder": filepath.ToSlash(filepath.Dir(rel)), "pinned": entry.Metadata.Pinned, "archived": !entry.Metadata.ArchivedAt.IsZero(), "last_activity": lastActivity})
	}
	for _, chat := range chats {
		if chat["folder"] == "." {
			chat["folder"] = ""
		}
	}
	categories, keys := s.chatCategories(store, entries)
	listed := make(map[string]bool, len(chats))
	for _, chat := range chats {
		id, _ := chat["id"].(string)
		listed[id] = true
		chat["workspace_key"] = keys[id]
		chat["categories"] = categories.Memberships[id]
		chat["pinned"] = slices.Contains(categories.Memberships[id], chatstore.PinnedCategory)
	}
	for _, item := range sessions {
		if item.Role != "b" || item.Scratch || listed[item.ID] {
			continue
		}
		memberships := categories.Memberships[item.ID]
		chats = append(chats, map[string]any{
			"id": item.ID, "name": item.Label, "folder": "", "archived": false,
			"last_activity": item.Created.UTC().Format(time.RFC3339Nano),
			"workspace_key": keys[item.ID], "categories": memberships, "pinned": slices.Contains(memberships, chatstore.PinnedCategory),
		})
	}
	return jsonReply(200, map[string]any{"root": root, "folders": folders, "chats": chats, "categories": categories.Categories, "workspaces": categories.Workspaces, "exceptions": categories.Exceptions})
}

type deleteAllInput struct {
	Confirm bool `json:"confirm"`
}

func (s *Server) deleteAllChats(w http.ResponseWriter, r *http.Request) {
	pageOp(w, r, s.deleteEveryChat)
}

func (s *Server) deleteEveryChat(_ caller, body deleteAllInput) reply {
	if !body.Confirm {
		return errorReply(400, "confirmation is required", "confirm")
	}
	items := s.registry.ListEntries()
	if s.schedules != nil && s.scheduler != nil {
		for _, item := range items {
			s.scheduler.CancelOwnedSchedules(item.ID)
		}
	}
	for _, item := range items {
		if item.IsRunning() {
			return errorReply(http.StatusConflict, item.Label+" is running", "chat")
		}
	}
	deleted, warnings := 0, []string{}
	for _, item := range items {
		chat, found := s.registry.Get(item.ID)
		if !found {
			warnings = append(warnings, item.Label+" could not be opened for deletion")
			continue
		}
		if !chat.IsClosed() {
			if err := s.registry.Close(item.ID); err != nil {
				warnings = append(warnings, item.Label+" could not be closed")
				continue
			}
		}
		_, left, err := s.deleteChat(chat)
		if err != nil {
			log.Printf("delete all chat record failed: %v", err)
			warnings = append(warnings, item.Label+" could not be deleted")
			continue
		}
		deleted++
		warnings = append(warnings, left...)
	}
	return jsonReply(200, map[string]any{"deleted": deleted, "message": chatDeletionMessage(deleted, warnings)})
}
