package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"testing"

	"harness/internal/config"
)

// Item 36n check 8: a run's end record carries the stopping-point counts, numbers only.
func TestARunsEndRecordCountsItsStoppingPoints36n(t *testing.T) {
	requests := 0
	runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		requests++
		if requests == 1 {
			delta := map[string]any{"content": "SECRET-WORDS I will write the file now.", "tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function", "function": map[string]any{"name": "write_file", "arguments": `{"path":"a","content":"a"}`}}}}
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": "tool_calls"}}})
			return
		}
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}})
	}, func(*config.Config) {})
	defer closeServer()
	if reason, detail, _ := runner.Run(context.Background(), item, "r1"); reason != "done" {
		t.Fatalf("%s %s", reason, detail)
	}
	points, ok := runner.stopping.take(item.ID, "r1")
	if !ok || points.WordsBesideToolCall != 1 || len(points.SharesPct) != 1 {
		t.Fatalf("points=%+v ok=%t", points, ok)
	}
	encoded, _ := json.Marshal(points.record())
	if regexp.MustCompile(`SECRET|write the file`).Match(encoded) || !regexp.MustCompile(`^\{"command_ok_after_edit":0,"replies_without_tool_call":0,"shares_pct":\[\d+\],"todo_done":0,"words_beside_tool_call":1\}$`).Match(encoded) {
		t.Fatalf("record %s", encoded)
	}
	if _, again := runner.stopping.take(item.ID, "r1"); again {
		t.Fatal("a record was kept after it was taken")
	}
}

func TestStoppingPointsCountTodoAndCommandsAfterEdits36n(t *testing.T) {
	var p stoppingPoints
	todo := func(statuses ...string) map[string]any {
		items := []any{}
		for _, status := range statuses {
			items = append(items, map[string]any{"text": "x", "status": status})
		}
		return map[string]any{"items": items}
	}
	p.afterTool("todo", todo("done", "pending"), true, 40)
	p.afterTool("todo", todo("done", "pending"), true, 41) // nothing newly done
	p.afterTool("todo", todo("done", "done"), true, 42)
	p.afterTool("edit_file", nil, true, 50)
	p.afterTool("shell", nil, true, 51)
	p.afterTool("shell", nil, true, 52) // not directly after an edit
	p.afterTool("write_file", nil, true, 60)
	p.afterTool("shell", nil, false, 61) // failed
	if p.TodoDone != 2 || p.CommandOKAfterEdit != 1 || len(p.SharesPct) != 3 || p.SharesPct[2] != 51 {
		t.Fatalf("%+v", p)
	}
	for i := 0; i < 100; i++ {
		p.at(70)
	}
	if len(p.SharesPct) != maxStoppingShares {
		t.Fatalf("shares grew to %d", len(p.SharesPct))
	}
}
