package agent

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/tools"
)

func TestEmptyReplyAfterTool(t *testing.T) {
	const reminder = "Your last reply held no answer and no tool call. Go on with the next step, or give your answer."
	for _, tc := range []struct {
		name, steps, stop string
		nudges            int
	}{
		{"resumes after thinking", "trta", "done", 1},
		{"two consecutive", "trr", "reply_empty_reasoning_shown", 1},
		{"two blank", "tee", "reply_empty", 1},
		{"tool resets", "trtra", "done", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				index := int(calls.Add(1)) - 1
				if index >= len(tc.steps) {
					t.Error("unexpected additional turn")
					streamReply(t, w, "end")
					return
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				if index > 0 && (tc.steps[index-1] == 'r' || tc.steps[index-1] == 'e') && !bytes.Contains(body, []byte(reminder)) {
					t.Error("missing reminder in next request")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				delta := map[string]any{}
				finish := "stop"
				switch tc.steps[index] {
				case 't':
					finish = "tool_calls"
					delta["tool_calls"] = []any{map[string]any{"index": 0, "type": "function", "id": fmt.Sprintf("read-%d", index), "function": map[string]any{"name": "todo", "arguments": `{"action":"read"}`}}}
				case 'r':
					delta["reasoning_content"] = "work remains"
				case 'a':
					delta["content"] = "finished"
				}
				writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": finish}}})
			}))
			defer server.Close()
			runner, item, _, cfg := fallbackConnectionFixture(t, server.URL, "", "", 32768)
			cfg.Approval.Mode = config.ApprovalModeBoundaryOnly
			runner.tools = tools.New(tools.NewTodo())
			item.ToolsEnabled["todo"] = true
			item.Append(events.Message{ID: "ask", Role: "user", Category: "history", Content: "fixture"})
			reason, detail, _ := runner.Run(t.Context(), item, "run")
			msgs := item.MessagesCopy()
			n := 0
			for _, m := range msgs {
				if m.Role == "harness" && m.Content == reminder {
					n++
				}
			}
			if reason != tc.stop || n != tc.nudges || int(calls.Load()) != len(tc.steps) {
				t.Fatalf("reason=%s detail=%q reminders=%d requests=%d", reason, detail, n, calls.Load())
			}
			want := map[string]string{"done": "finished", "reply_empty": "[model returned an empty reply]", "reply_empty_reasoning_shown": "work remains\n\n[answer taken from the model's reasoning]"}
			if got := msgs[len(msgs)-1].Content; got != want[tc.stop] {
				t.Fatalf("final %q", got)
			}
		})
	}
}
