package session

import (
	"crypto/rand"
	"errors"
	"path/filepath"

	"harness/internal/events"
)

// WithIdleChatWorkspace checks the same submission and folder locks for preview
// and for the confirmed move. An empty destination leaves the binding alone.
func (r *Registry) WithIdleChatWorkspace(id string, update func(ListEntry) (string, bool, error)) error {
	return r.withIdleChatWorkspace(id, false, update)
}

func (r *Registry) WithIdleDraftWorkspace(id string, update func(ListEntry) (string, bool, error)) error {
	return r.withIdleChatWorkspace(id, true, update)
}

func (r *Registry) withIdleChatWorkspace(id string, draft bool, update func(ListEntry) (string, bool, error)) error {
	item, exists := r.Get(id)
	if !exists {
		return ErrChatMoveMissing
	}
	moved := false
	defer func() {
		if moved && r.FinishedChanged != nil {
			r.FinishedChanged(item.listEntry(), false)
		}
	}()
	item.mu.Lock()
	defer item.mu.Unlock()
	switch {
	case item.deleting:
		return ErrChatMoveMissing
	case item.ReadOnlyHistory || item.Owner == "phone" || item.Origin == "scheduled":
		return ErrChatMoveScope
	case item.folderUsers > 0 || item.submitting > 0 || runInProgress(item.Run.Status):
		return ErrChatMoveBusy
	}
	if draft && (Snapshot{Run: item.Run, QueuedMessages: item.queuedMessages, ModelTurns: item.modelTurns, Messages: item.Messages}).started() {
		return errors.New("This chat has started. Review the folder move first.")
	}
	destination, scratch, err := update(ListEntry{ID: id, Label: item.Label, Workspace: item.Workspace, Scratch: item.Scratch, Created: item.CreatedAt})
	if err != nil || destination == "" {
		return err
	}
	data := map[string]any{"workspace": destination, "scratch": scratch, "project_roots": []string{}, "project_files": []string{}, "project_notes": []string{}, "project_content": "", "memory_path": "", "memory_content": ""}
	if _, err := r.bus.PublishWithError(events.New(events.SessionUpdated, id, "", data)); err != nil {
		return err
	}
	moved = true
	item.Workspace, item.Scratch, item.WorkspaceMissing = destination, scratch, false
	item.ProjectBlock, item.ProjectFiles, item.ProjectNotes, item.ProjectRoots = "", nil, nil, nil
	item.MemoryBlock, item.MemoryPath = "", ""
	item.ProjectRouting, item.projectPending = true, true
	item.projectExclude = r.excludeProjectPath(destination, scratch)
	if draft {
		return nil
	}
	line := "The chat's working folder changed. Use the current working folder for subsequent work."
	message := events.Message{ID: "m-folder-" + rand.Text(), Role: "harness", Category: "history", Content: line, Tokens: 22, Estimated: true}
	if _, err := r.bus.PublishWithError(events.New(events.MessageAppended, id, "", events.MessageAppendData{Message: message})); err != nil {
		return err
	}
	item.appendLocked(message)
	return nil
}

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
