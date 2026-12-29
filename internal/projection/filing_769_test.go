package projection

import (
	"harness/internal/events"
	"testing"
)

func TestFiledRow769(t *testing.T) {
	snap := Snapshot{Chat: []ChatEntry{{Type: "tool", CallID: "call", Content: "original", Result: map[string]any{"ok": true}}}, Messages: []events.Message{{Role: "tool", ToolCallID: "call", ID: "m-9", Content: "original"}}}
	got := projectMessageUpdated(snap, map[string]any{"id": "m-9", "patch": map[string]any{"filed": "saved", "tokens": 20, "content": "short", "elided": true}}, nil)
	if got.Messages[0].Content != "short" || !got.Messages[0].Elided || got.Messages[0].Filed != "saved" || got.Chat[0].Result["filed"] != true || got.Chat[0].Content != "original" || snap.Chat[0].Result["filed"] != nil {
		t.Fatal("filed projection")
	}
}
