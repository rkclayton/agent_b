package chats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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

// Match is one chat search hit.
type Match struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Line      string `json:"line"`
	MessageID string `json:"message_id"`
	EntryKey  string `json:"entry_key,omitempty"`
	Archived  bool   `json:"archived"`
	activity  time.Time
}

// Search finds query in every stored chat, newest activity first, fifty at most.
func (s *Chats) Search(query string, paired bool) (int, any, error) {
	writers := s.deps().Writers
	query = strings.TrimSpace(query)
	answer := struct {
		Matches []Match `json:"matches"`
	}{Matches: []Match{}}
	if len([]rune(query)) < 2 || writers == nil || s.Store() == nil {
		return 200, answer, nil
	}
	entries, err := s.Store().Scan()
	if err != nil {
		return 0, nil, actionError(paired, 500, err)
	}
	for _, entry := range entries {
		message, found, searchErr := writers.SearchChatMessage(entry.Metadata.ID, query)
		if os.IsNotExist(searchErr) {
			continue
		}
		if searchErr != nil {
			return 0, nil, actionError(paired, 500, searchErr)
		}
		if found && message.RetainedRow {
			// A candidate in an interrupted event or old seed is only a hit if
			// its visible transcript still contains the passage.
			path := filepath.Join(writers.ChatDir(), entry.Metadata.ID+".jsonl")
			view, err := projection.ProjectFileState(path, 0)
			if err != nil {
				return 0, nil, actionError(paired, 500, err)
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
		match := Match{ID: entry.Metadata.ID, Name: entry.Metadata.Label, Line: matchLine(message.Content, query), MessageID: message.ID, Archived: !entry.Metadata.ArchivedAt.IsZero(), activity: activity}
		if !paired {
			match.EntryKey = projection.ChatMessageEntryKey(message)
		}
		answer.Matches = append(answer.Matches, match)
	}
	sort.SliceStable(answer.Matches, func(i, j int) bool { return answer.Matches[i].activity.After(answer.Matches[j].activity) })
	if len(answer.Matches) > 50 {
		answer.Matches = answer.Matches[:50]
	}
	return 200, answer, nil
}

func matchLine(content, query string) string {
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

// TreeInput is one change to the chat tree.
type TreeInput struct {
	Action, Parent, Path, Name, ID, Folder string
	Pinned                                 bool
	Category, From, To, Workspace          string // item 346: category actions
	Token                                  string
	Confirm                                bool
}

// Act changes the chat tree. The page is answered with the whole tree; a paired
// phone with the chat it changed.
func (s *Chats) Act(_ context.Context, body TreeInput, paired bool) (int, any, error) {
	defer s.LockMutation()()
	store := s.Store()
	var err error
	var changed map[string]any
	var affected []string
	switch body.Action {
	case "workspace-move-preview", "workspace-move", "workspace-bind":
		return s.workspaceMove(body, paired)
	case "workspace-heading-remember", "workspace-heading-remove":
		if body.Action == "workspace-heading-remember" {
			chat, ok := s.registry.Get(body.ID)
			if !ok {
				return 0, nil, refuse(http.StatusNotFound, "The chat is no longer available.", "chats")
			}
			path, scratch := chat.WorkspaceLocation()
			if !scratch && path != "" {
				_, err = s.changeHeading(chatstore.WorkspaceKey(path), path)
			}
		} else {
			_, err = s.changeHeading(body.Workspace, "")
		}
	case "add":
		var destination string
		destination, err = store.AddFolder(body.Parent, body.Name)
		if err == nil {
			affected = []string{destination}
			changed = map[string]any{"operation": "add", "path": s.RelativePath(destination)}
		}
	case "rename":
		var destination string
		if !filepath.IsLocal(body.Path) || filepath.Clean(body.Path) == "." {
			return 0, nil, actionError(paired, 400, fmt.Errorf("invalid folder"))
		}
		resume := s.pauseMutation("", filepath.Join(store.Root(), body.Path))
		destination, err = store.RenameFolder(body.Path, body.Name)
		resume()
		if err == nil {
			affected = []string{filepath.Join(store.Root(), body.Path), destination}
			changed = map[string]any{"operation": "rename", "path": filepath.ToSlash(filepath.Clean(body.Path)), "value": s.RelativePath(destination)}
		}
	case "delete":
		if !filepath.IsLocal(body.Path) || filepath.Clean(body.Path) == "." {
			return 0, nil, actionError(paired, 400, fmt.Errorf("invalid folder"))
		}
		resume := s.pauseMutation("", filepath.Join(store.Root(), body.Path))
		err = store.DeleteFolder(body.Path)
		resume()
		if err == nil {
			affected = []string{filepath.Join(store.Root(), body.Path)}
			changed = map[string]any{"operation": "delete", "path": filepath.ToSlash(filepath.Clean(body.Path))}
		}
	case "move":
		var destination string
		if paired {
			if store == nil {
				return 0, nil, refuse(http.StatusBadRequest, "chat_folder_invalid", "folder")
			}
			f, lookupErr := s.PhoneCatalog()
			if lookupErr != nil {
				return 0, nil, lookupErr
			}
			path := f.Paths[body.Folder]
			if path != "" || body.Folder == "" {
				useWorkspace := path != ""
				if item, ok := s.registry.Get(body.ID); ok {
					_, scratch := item.WorkspaceLocation()
					useWorkspace = useWorkspace || !scratch
				}
				if useWorkspace {
					body.Action = "workspace-move"
					body.Workspace = chatstore.WorkspaceKey(path)
					return s.workspaceMove(body, true)
				}
			}
			if _, err = store.ExistingFolder(body.Folder); err != nil {
				return 0, nil, refuse(http.StatusBadRequest, "chat_folder_invalid", "folder")
			}
		}
		resume := s.pauseMutation(body.ID)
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
			return 0, nil, MoveError(err)
		}
		if err == nil {
			affected = []string{destination}
			changed = map[string]any{"operation": "move", "session_id": body.ID, "folder": s.RelativePath(filepath.Dir(destination))}
		}
	case "pin":
		// item 346: Pinned is a category; the phone's pin keeps working through it
		assignment := chatstore.Assignment{Chat: body.ID, ChatWorkspace: s.workspaceKey(body.ID)}
		if body.Pinned {
			assignment.To = chatstore.PinnedCategory
		} else {
			assignment.From = chatstore.PinnedCategory
		}
		_, err = store.Categories().Assign(assignment)
	case "category-create", "category-rename", "category-delete", "category-assign":
		changed, err = s.categoryAction(store, body.Action, body.Category, body.Name, body.ID, body.Workspace, body.From, body.To)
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
		return 0, nil, refuse(400, "unknown chat tree action", "action")
	}
	if err != nil {
		return 0, nil, actionError(paired, http.StatusConflict, err)
	}
	if len(affected) > 0 {
		s.refreshMutation(body.ID, affected...)
	}
	if changed != nil {
		s.deps().Bus.Publish(events.New(events.ChatListPatch, "", "", changed))
	}
	if paired {
		if body.Action == "move" {
			return http.StatusOK, map[string]any{"session_id": body.ID, "folder": changed["folder"]}, nil
		}
		return http.StatusOK, map[string]any{"session_id": body.ID, "archived": body.Action == "archive"}, nil
	}
	return s.Tree()
}

// MoveError is a paired phone's answer to a move that failed.
func MoveError(err error) error {
	switch {
	case errors.Is(err, chatstore.ErrChatFolder):
		return refuse(http.StatusBadRequest, "chat_folder_invalid", "folder")
	case errors.Is(err, session.ErrChatMoveMissing), errors.Is(err, chatstore.ErrChatNotFound):
		return refuse(http.StatusNotFound, "chat_not_found", "session_id")
	case errors.Is(err, session.ErrChatMoveScope):
		return refuse(http.StatusForbidden, "chat_scope_required", "session_id")
	case errors.Is(err, session.ErrChatMoveBusy):
		return refuse(http.StatusConflict, "chat_busy", "session_id")
	default:
		return refuse(http.StatusConflict, "chat_move_failed", "chats")
	}
}

func (s *Chats) RelativePath(path string) string {
	relative, err := filepath.Rel(s.Store().Root(), path)
	if err != nil || relative == "." {
		return ""
	}
	return filepath.ToSlash(relative)
}

// Rename renames a stored chat's folder to label.
func (s *Chats) Rename(id, label string) (string, error) {
	defer s.LockMutation()()
	resume := s.pauseMutation(id)
	path, err := s.Store().Rename(id, label)
	resume()
	if err == nil {
		s.refreshMutation(id, path)
	}
	return path, err
}

func (s *Chats) Folders() ([]string, error) {
	folders := []string{}
	store := s.Store()
	if store == nil {
		return folders, nil
	}
	if folders, ok := s.cachedFolders(); ok {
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
		relative := s.RelativePath(path)
		if chatstore.AppOwnedFolder(relative) {
			return filepath.SkipDir
		}
		folders = append(folders, relative)
		return nil
	})
	return folders, err
}

// Decorate gives each listed chat its folder and last activity, and returns the folders.
func (s *Chats) Decorate(sessions map[string]projection.Snapshot) []string {
	folders, _ := s.Folders()
	store := s.Store()
	if store == nil {
		return folders
	}
	entries, err := s.cachedEntries()
	if err != nil {
		return folders
	}
	for _, entry := range entries {
		if value, found := sessions[entry.Metadata.ID]; found {
			sessions[entry.Metadata.ID] = s.DecorateRow(value, entry)
		}
	}
	return folders
}

func (s *Chats) OmitArchived(sessions map[string]projection.Snapshot) {
	for id := range s.ArchivedIDs() {
		delete(sessions, id)
	}
}

func (s *Chats) ArchivedIDs() map[string]bool {
	ids := map[string]bool{}
	store := s.Store()
	if store == nil {
		return ids
	}
	entries, err := s.cachedEntries()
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

// DecorateRow gives one chat its list row's folder and last activity.
func (s *Chats) DecorateRow(value projection.Snapshot, entry chatstore.Entry) projection.Snapshot {
	value.Folder = s.RelativePath(filepath.Dir(entry.Path))
	value.LastActivity = LatestActivity(value)
	if value.LastActivity == "" {
		activity := entry.Metadata.LastActivity
		if !activity.IsZero() {
			value.LastActivity = activity.UTC().Format(time.RFC3339Nano)
		}
	}
	return value
}

func LatestActivity(value projection.Snapshot) string {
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

func LatestTurnActivityPatch(value projection.Snapshot, patch projection.Patch) string {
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

// Archived is a paired phone's list of archived chats.
func (s *Chats) Archived() (int, any, error) {
	chats := []map[string]string{}
	var projector *projection.Store
	if view := s.deps().View; view != nil {
		projector, _ = view()
	}
	if store := s.Store(); store != nil {
		entries, err := s.cachedEntries()
		if err != nil {
			return 0, nil, refuse(http.StatusInternalServerError, "could not list archived chats", "chats")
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
	return http.StatusOK, map[string]any{"chats": chats}, nil
}

// Tree is the page's whole chat tree.
func (s *Chats) Tree() (int, any, error) {
	// Replay has projected sessions but deliberately has no writable chat store.
	// Settings still asks for the global chat tree, so answer with the honest
	// empty filesystem view instead of dereferencing the absent store.
	store := s.Store()
	if store == nil {
		return http.StatusOK, map[string]any{"root": "", "folders": []string{}, "chats": []map[string]string{}}, nil
	}
	projector := s.deps().Projector
	root := store.Root()
	entries, err := s.cachedEntries()
	if err != nil {
		return 0, nil, refuse(500, err.Error(), "chats")
	}
	folders, _ := s.Folders()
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
		if projector != nil {
			if current, ok := projector.CurrentChat(entry.Metadata.ID, false); ok {
				if current.Label != "" {
					name = current.Label
				}
				if stamp := LatestActivity(current); stamp != "" {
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
	categories, keys := s.categories(store, entries)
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
	headings, err := s.listedWorkspaces()
	if err != nil {
		return 0, nil, refuse(500, "The folder list could not be read.", "chats")
	}
	return 200, map[string]any{"root": root, "folders": folders, "chats": chats, "categories": categories.Categories, "workspaces": categories.Workspaces, "exceptions": categories.Exceptions, "workspace_headings": headings}, nil
}
