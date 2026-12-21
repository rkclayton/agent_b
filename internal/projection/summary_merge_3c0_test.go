package projection

import (
	"testing"

	"harness/internal/events"
)

// Item 3c0: a reopened chat carries the kept summaries in the order the run had them,
// newest first, and a merge leaves only the merged one ahead of the rest.
func TestKeptAndMergedSummariesReopenInTheRunsOrder3c0(t *testing.T) {
	state := seeded(t)
	state.Messages = []events.Message{{ID: "task", Role: "user", Content: "task", Category: "history"}}
	offset := int64(100)
	apply := func(kind string, data map[string]any) {
		t.Helper()
		offset += 100
		next, _, err := Next(state, Record{Cursor: Cursor{Generation: "main.events", Offset: offset}, Event: events.Event{SessionID: "main", RunID: "run", Type: kind, Data: data}})
		if err != nil {
			t.Fatal(err)
		}
		state = next
	}
	summary := func(id string) events.Message {
		return events.Message{ID: id, Role: "harness", Category: "summary", Content: "DONE: " + id}
	}
	for _, id := range []string{"s1", "s2", "s3"} {
		apply(events.MessageAppended, map[string]any{"message": events.Message{ID: "work-" + id, Role: "assistant", Category: "history"}})
		apply(events.Compaction, map[string]any{"kind": "fresh", "affected_ids": []string{"work-" + id}, "summary_message_id": id})
		apply(events.MessageAppended, map[string]any{"message": summary(id)})
	}
	order := func() []string {
		ids := []string{}
		for _, message := range state.Messages {
			ids = append(ids, message.ID)
		}
		return ids
	}
	if got := order(); len(got) != 4 || got[0] != "s3" || got[1] != "s2" || got[2] != "s1" || got[3] != "task" {
		t.Fatalf("kept order %v, want s3 s2 s1 task", got)
	}
	apply(events.Compaction, map[string]any{"kind": "merge", "outcome": "merged", "affected_ids": []string{"s3", "s2", "s1"}, "summary_message_id": "merged"})
	apply(events.MessageAppended, map[string]any{"message": summary("merged")})
	if got := order(); len(got) != 2 || got[0] != "merged" || got[1] != "task" {
		t.Fatalf("after the merge %v, want merged task", got)
	}
	// a failed merge removes nothing
	apply(events.Compaction, map[string]any{"kind": "merge", "outcome": "kept", "fallback_reason": "error"})
	if got := order(); len(got) != 2 {
		t.Fatalf("a kept merge changed the messages: %v", got)
	}
}
