package session

import (
	"harness/internal/chatstore"
	"harness/internal/events"
)

// ProjectChats lists active project chats which can have no managed folder.
// Bind the lookup to the writer used for the search across a profile switch.
func (r *Registry) ProjectChats(w *events.Writers) []chatstore.Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.writers != w {
		return nil
	}
	var entries []chatstore.Entry
	for _, s := range r.sessions {
		if m, ok := s.projectChatMetadata(); ok {
			entries = append(entries, chatstore.Entry{Metadata: m})
		}
	}
	for _, d := range r.deferred {
		if m, ok := d.entry.projectChatMetadata(); ok {
			entries = append(entries, chatstore.Entry{Metadata: m})
		}
	}
	return entries
}
func (r *Registry) ProjectChat(w *events.Writers, id string) (chatstore.Metadata, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[id]
	if r.writers == w && s == nil && r.deferred[id] != nil {
		return r.deferred[id].entry.projectChatMetadata()
	}
	if r.writers != w || s == nil {
		return chatstore.Metadata{}, false
	}
	return s.projectChatMetadata()
}
func (s *Session) projectChatMetadata() (chatstore.Metadata, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return chatstore.Metadata{ID: s.ID, Created: s.CreatedAt, Label: s.Label}, !s.Scratch
}

func (e ListEntry) projectChatMetadata() (chatstore.Metadata, bool) {
	return chatstore.Metadata{ID: e.ID, Label: e.Label, Created: e.Created}, !e.Scratch && !e.Created.IsZero()
}
