package projection

import (
	"testing"

	"harness/internal/events"
)

// Item 351 check 2: a chat created while no page is subscribed (a scheduled run, a
// phone-started run with the desktop window closed) is projected all the same, so a tool
// result in it can be found — the visualization tool's source — without a page open.
func TestAChatCreatedWithNoPageOpenIsProjected351(t *testing.T) {
	store := NewStore()
	offset := int64(0)
	apply := func(kind string, data map[string]any) {
		offset += 100
		store.Apply(events.Event{SessionID: "headless", RunID: "run", Type: kind, Data: data}, events.LogCursor{Generation: "headless.events", Offset: offset})
	}
	apply(events.SessionCreated, map[string]any{"session": map[string]any{"id": "headless"}})
	apply(events.ToolCallEvent, map[string]any{"name": "call_service", "call_id": "read", "args": map[string]any{}})
	apply(events.ToolResult, map[string]any{"name": "call_service", "call_id": "read", "ok": true, "preview": "{}"})
	state := store.CurrentSnapshot()["headless"]
	if state.ID != "headless" || len(state.Chat) == 0 {
		t.Fatalf("the chat was not projected: %+v", state)
	}
	key := ""
	for _, entry := range state.Chat {
		if entry.Type == "tool" && entry.Result != nil {
			key = entry.Key
		}
	}
	if _, found := store.RecentToolResult("headless", key); key == "" || !found {
		t.Fatalf("the tool result is not found: key=%q chat=%+v", key, state.Chat)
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
