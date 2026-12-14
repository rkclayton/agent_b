package session

import (
	"errors"
	"path/filepath"

	"harness/internal/events"
)

var (
	ErrChatMoveMissing = errors.New("chat_not_found")
	ErrChatMoveScope   = errors.New("chat_scope_required")
	ErrChatMoveBusy    = errors.New("chat_busy")
)

// MoveIdleChatHome holds the same session locks as submission until the chat's
// managed workspace and its folder on disk agree. Shared repository workspaces
// remain at their selected paths when the chat's list folder changes.
func (r *Registry) MoveIdleChatHome(id string, move func() (string, error)) (string, error) {
	item, exists := r.Get(id)
	if !exists {
		return "", ErrChatMoveMissing
	}
	r.mu.Lock()
	if r.sessions[id] != item {
		r.mu.Unlock()
		return "", ErrChatMoveMissing
	}
	item.mu.Lock()
	var destination string
	var err error
	var changed bool
	switch {
	case item.deleting:
		err = ErrChatMoveMissing
	case item.ReadOnlyHistory || item.Owner == "phone" || item.Origin == "scheduled":
		err = ErrChatMoveScope
	case item.folderUsers > 0 || item.submitting > 0 || runInProgress(item.Run.Status):
		err = ErrChatMoveBusy
	default:
		destination, err = move()
		changed = err == nil && item.Scratch && filepath.Clean(item.Workspace) != filepath.Clean(destination)
		if changed {
			item.Workspace, item.WorkspaceMissing = destination, false
		}
	}
	item.mu.Unlock()
	r.mu.Unlock()
	if changed {
		r.bus.Publish(events.New(events.SessionUpdated, id, "", map[string]any{"session_id": id, "workspace": destination}))
	}
	return destination, err
}
