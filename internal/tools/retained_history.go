package tools

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"harness/internal/chatstore"
	"harness/internal/events"
	"harness/internal/session"
)

// RetainedContent checks recalled quotations against today's source and binding
// before an existing conversation is sent to a model again.
func (r *Recall) RetainedContent(ctx context.Context, s *session.Session, m events.Message) string {
	if m.Role != "tool" || m.Name != "recall" || !strings.Contains(m.Content, "historical_evidence") {
		return m.Content
	}
	const unavailable = "Historical evidence unavailable."
	if r.record == nil || r.config == nil {
		return unavailable
	}
	w, ok := r.record().(*events.Writers)
	if !ok || w == nil {
		return unavailable
	}
	var page struct{ Entries []recallEntry }
	if json.Unmarshal([]byte(m.Content), &page) != nil {
		return unavailable
	}
	allowed := visibleChatAgent(r.config(), s.OwnerIDCopy())
	store := chatstore.New(w.ChatDir())
	for _, e := range page.Entries {
		if e.Message != nil && strings.Contains(e.Message.Content, "historical_evidence") {
			return unavailable
		}
		if e.Historical == nil {
			continue
		}
		if !e.Untrusted || e.ChatID == "" || e.Historical.Message == "" || e.Historical.Text == "" {
			return unavailable
		}
		entry, found, err := store.Find(e.ChatID)
		if err == nil && !found && r.registry != nil {
			entry.Metadata, found = r.registry.ProjectChat(w, e.ChatID)
		}
		if err != nil || !found || entry.Metadata.Created.Format(time.RFC3339Nano) != e.Created || entry.Metadata.Label != e.Title {
			return unavailable
		}
		match, eligible, err := w.PastChatMatch(ctx, e.ChatID, e.Historical.Text, e.Historical.Message, allowed, e.Lines...)
		if err != nil || !eligible || match.Text == "" {
			return unavailable
		}
	}
	return m.Content
}
