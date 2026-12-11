package events

import "testing"

func TestSearchRestoredAndInterruptedReply375(t *testing.T) {
	w := testWriters(t, t.TempDir())
	t.Cleanup(func() { _ = w.Close() })
	for _, e := range []Event{
		New(SessionCreated, "saved", "", map[string]any{"chat": []any{map[string]any{"type": "agent", "key": "turn:earlier:2", "text": "A restored answer"}, map[string]any{"type": "tool", "key": "raw", "text": "private fixture payload"}}}),
		New(MessageAppended, "saved", "", map[string]any{"message": Message{ID: "hidden", Role: "harness", Content: "An interrupted answer"}}),
		New(RunAborted, "saved", "r3", map[string]any{"turn": 2, "partial_output": map[string]any{"content": "An interrupted answer", "reasoning": "private fixture reasoning", "tool_result": "private fixture output"}}),
	} {
		if err := w.Write(e); err != nil {
			t.Fatal(err)
		}
	}
	restored, ok, err := w.SearchChatMessage("saved", "restored answer")
	if err != nil || !ok || restored.EntryKey != "turn:earlier:2" {
		t.Fatalf("restored row = %+v, %v", restored, err)
	}
	partial, ok, err := w.SearchChatMessage("saved", "interrupted answer")
	if err != nil || !ok || partial.RunID != "r3" || partial.Turn != 2 || partial.Role != "assistant" {
		t.Fatalf("partial row = %+v, %v", partial, err)
	}
	if _, ok, err = w.SearchChatMessage("saved", "private fixture"); err != nil || ok {
		t.Fatalf("hidden content matched: %v, %v", ok, err)
	}
}
