package projection

import (
	"path/filepath"
	"testing"

	"harness/internal/events"
)

// Item 351 check 2: a chat created while no page is subscribed (a scheduled run, a
// phone-started run with the desktop window closed) has its tool results found all the
// same — the visualization tool's source — by projecting it once from its journal.
func TestAChatCreatedWithNoPageOpenIsProjected351(t *testing.T) {
	writers, err := events.NewWriters(filepath.Join(t.TempDir(), "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writers.Close() })
	if _, err := writers.OpenSession("headless"); err != nil {
		t.Fatal(err)
	}
	store, bus := NewStore(), events.NewBus()
	bus.SetDurableSink(writers.WriteRecord, store.Apply, store.MarkStale)
	bus.Publish(events.New(events.SessionCreated, "headless", "", map[string]any{"session": map[string]any{"id": "headless", "label": "headless", "run": map[string]any{"status": "idle"}, "tools": []any{}, "messages": []any{}}}))
	bus.Publish(events.New(events.ToolCallEvent, "headless", "run", map[string]any{"name": "call_service", "call_id": "read", "args": map[string]any{}}))
	bus.Publish(events.New(events.ToolResult, "headless", "run", map[string]any{"name": "call_service", "call_id": "read", "ok": true, "preview": "{}"}))
	if _, found := store.RecentToolResult("headless", "tool:read"); !found {
		t.Fatalf("the tool result is not found; chat=%+v", store.CurrentSnapshot()["headless"].Chat)
	}
	bus.Publish(events.New(events.ToolCallEvent, "headless", "run", map[string]any{"name": "call_service", "call_id": "again", "args": map[string]any{}}))
	bus.Publish(events.New(events.ToolResult, "headless", "run", map[string]any{"name": "call_service", "call_id": "again", "ok": true, "preview": "{}"}))
	if _, found := store.RecentToolResult("headless", "tool:again"); !found {
		t.Fatal("a result after the seed is not folded")
	}
}

// Item 351 check 1: a question's answer is kept on its card, through compaction and on
// reopen (a fresh projection of the same journal).
func TestAQuestionsAnswerSurvivesCompactionAndReopen351(t *testing.T) {
	var journal []Record
	state := Empty("main")
	apply := func(kind string, data map[string]any) {
		t.Helper()
		record := Record{Cursor: Cursor{Generation: "main.events", Offset: int64(len(journal)+1) * 100}, Event: events.Event{SessionID: "main", RunID: "run", Type: kind, Data: data}}
		journal = append(journal, record)
		next, _, err := Next(state, record)
		if err != nil {
			t.Fatal(err)
		}
		state = next
	}
	apply(events.ApprovalRequired, map[string]any{"call_id": "ask-1", "name": "ask", "kind": "question", "question": "Which folder?"})
	apply(events.ApprovalDecided, map[string]any{"call_id": "ask-1", "decision": "answered", "answer": "The reports folder"})
	apply(events.MessageAppended, map[string]any{"message": events.Message{ID: "old", Role: "tool", Content: "The reports folder"}})
	apply(events.Compaction, map[string]any{"kind": "fresh", "affected_ids": []string{"old"}, "summary_message_id": "handoff"})
	answer := func(chat []ChatEntry) string {
		for _, entry := range chat {
			if entry.Type == "notice" && entry.Decision == "answered" {
				return entry.Answer
			}
		}
		return ""
	}
	if got := answer(state.Chat); got != "The reports folder" {
		t.Fatalf("after compaction the answer is %q", got)
	}
	reopened := Empty("main")
	for _, record := range journal {
		next, _, err := Next(reopened, record)
		if err != nil {
			t.Fatal(err)
		}
		reopened = next
	}
	if got := answer(reopened.Chat); got != "The reports folder" {
		t.Fatalf("after reopen the answer is %q", got)
	}
}
