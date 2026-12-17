package web

import (
	"errors"

	"harness/internal/chatstore"
)

// chatWorkspaceKey is a chat's working folder identity for categories (item
// 346): "" for a chat in its own folder, which takes chat-level actions only.
func (s *Server) chatWorkspaceKey(id string) string {
	for _, item := range s.registry.ListEntries() {
		if item.ID == id {
			if item.Scratch {
				return ""
			}
			return chatstore.WorkspaceKey(item.Workspace)
		}
	}
	return ""
}

// chatCategories migrates legacy pins and chat-list folders once, then
// resolves each live chat's memberships from its working folder and its own.
func (s *Server) chatCategories(store *chatstore.Store, entries []chatstore.Entry) (chatstore.CategoryView, map[string]string) {
	categories := store.Categories()
	_ = categories.MigrateLegacy(entries, store.Root())
	existing := make(map[string]bool, len(entries))
	for _, entry := range entries {
		existing[entry.Metadata.ID] = true
	}
	keys := map[string]string{}
	for _, item := range s.registry.ListEntries() {
		existing[item.ID] = true
		if item.Scratch {
			keys[item.ID] = ""
		} else {
			keys[item.ID] = chatstore.WorkspaceKey(item.Workspace)
		}
	}
	_ = categories.Prune(existing)
	view, err := categories.View(keys)
	if err != nil {
		view = chatstore.CategoryView{}
	}
	return view, keys
}

// chatCategoryAction changes organizational metadata only: no chat, file or
// working folder moves, and no chat's activity changes.
func (s *Server) chatCategoryAction(store *chatstore.Store, action, category, name, chat, workspace, from, to string) (map[string]any, error) {
	categories := store.Categories()
	switch action {
	case "category-create":
		id, err := categories.Create(name)
		return map[string]any{"operation": action, "category": id}, err
	case "category-rename":
		return map[string]any{"operation": action, "category": category}, categories.Rename(category, name)
	case "category-delete":
		return map[string]any{"operation": action, "category": category}, categories.Delete(category)
	}
	if chat == "" && workspace == "" {
		return nil, errors.New("name a chat or a working folder")
	}
	assignment := chatstore.Assignment{Workspace: workspace, From: from, To: to, NewName: name}
	if chat != "" {
		assignment.Workspace, assignment.Chat, assignment.ChatWorkspace = "", chat, s.chatWorkspaceKey(chat)
	}
	id, err := categories.Assign(assignment)
	return map[string]any{"operation": action, "category": id, "session_id": chat}, err
}
