package projection

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"harness/internal/events"
)

func TestGeneratedImageProjectionMatchesSharedNotice37d(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "appmessage", "testdata", "generated-images-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Notice Operation `json:"live_patch_operation"`
	}
	var notice ChatEntry
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(fixture.Notice.Value, &notice); err != nil || notice.Event == nil || notice.Event.Type != events.ImagesGenerated {
		t.Fatalf("invalid fixture notice: %v", err)
	}
	event := *notice.Event
	prior := Snapshot{ID: event.SessionID, Chat: []ChatEntry{{Type: "user", Key: "message:fixture-user", Text: "Make a picture."}}}
	record := Record{Cursor: Cursor{Generation: "fixture-chat.jsonl", Offset: 104}, Event: event}
	next, patch, err := Next(prior, record)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(notice)
	for _, operation := range patch.Operations {
		if operation.Path != fixture.Notice.Path || operation.Op != fixture.Notice.Op {
			continue
		}
		if string(operation.Value) != string(want) {
			t.Fatalf("projected %s, want %s", operation.Value, want)
		}
		if len(next.Chat) != 2 || next.Chat[1].Key != notice.Key {
			t.Fatal("the notice was lost from reopened history")
		}
		return
	}
	t.Fatalf("missing generated image patch: %+v", patch.Operations)
}
