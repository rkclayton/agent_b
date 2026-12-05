package tools

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"harness/internal/events"
	"harness/internal/session"
)

func TestTodoRegistryReadsTheLastSuccessfulList(t *testing.T) {
	registry := New(NewTodo())
	open := func(id string) *session.Session {
		return &session.Session{ID: id, ToolsEnabled: map[string]bool{"todo": true}}
	}
	chat, other := open("first"), open("second")
	read := map[string]any{"action": "read"}
	outcome := func(chat *session.Session, args map[string]any) CallOutcome {
		return registry.CallDetailed(t.Context(), chat, "todo", args)
	}
	if fresh := outcome(chat, read); !fresh.OK || fresh.Content != "[]" {
		t.Fatalf("fresh list: %+v", fresh)
	}
	items := make([]any, 20)
	for index := range items {
		items[index] = map[string]any{"status": "pending", "text": fmt.Sprintf("%02d %s", index, strings.Repeat("界", 117))}
	}
	if written := outcome(chat, map[string]any{"items": items}); !written.OK {
		t.Fatal(written)
	}
	if denied := outcome(chat, map[string]any{"items": append(items, items[0])}); denied.OK {
		t.Fatal("oversized write succeeded")
	}
	chat.ReplaceMessages([]events.Message{{Role: "harness", Category: "summary", Content: "Compacted fixture."}})
	got := outcome(chat, read)
	var tasks []events.TaskItem
	if !got.OK || json.Unmarshal([]byte(got.Content), &tasks) != nil || len(tasks) != len(items) {
		t.Fatalf("list after compaction: %+v", got)
	}
	for index, task := range tasks {
		if task.Text != items[index].(map[string]any)["text"] || task.Status != "pending" {
			t.Fatalf("task %d %+v", index, task)
		}
	}
	if isolated := outcome(other, read); isolated.Content != "[]" || !isolated.OK {
		t.Fatalf("another chat saw the list: %+v", isolated)
	}
	var group sync.WaitGroup
	for range 16 {
		group.Add(1)
		go func() {
			defer group.Done()
			if repeated := outcome(chat, read); !repeated.OK || repeated.Content != got.Content {
				t.Errorf("concurrent read changed the list: %+v", repeated)
			}
		}()
	}
	group.Wait()
	if cleared := outcome(chat, map[string]any{"items": []any{}}); !cleared.OK {
		t.Fatal(cleared)
	}
	if empty := outcome(chat, read); empty.Content != "[]" || !empty.OK {
		t.Fatalf("clear did not persist: %+v", empty)
	}
}
