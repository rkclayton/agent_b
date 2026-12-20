package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

func backstopFixture(t *testing.T, handler http.HandlerFunc, configure func(*config.Config)) (*Runner, *session.Session, func()) {
	t.Helper()
	server := httptest.NewServer(handler)
	cfg := config.Defaults(t.TempDir())
	cfg.Context.Accounting = "estimated"
	configure(&cfg)
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", server.URL, "fake"
	connection.Context.NCtx, connection.Context.ReserveOutput = 32768, 8192
	connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = true, true
	connection.Capabilities.OverflowBehavior = "error"
	cfg.Connections = []config.Connection{connection}
	lookup := func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }
	runner := NewRunner(events.NewBus(), tools.New(&retryWriteTool{}), &PromptRenderer{text: "system"}, lookup, func() config.Config { return cfg })
	item := &session.Session{ID: "main", ConnectionID: connection.ID, Workspace: t.TempDir(), Runnable: true, ToolsEnabled: map[string]bool{"write_file": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	item.Append(events.Message{ID: "u1", Role: "user", Category: "history", Content: "work"})
	return runner, item, server.Close
}

func TestCallsContinuePastTheOldToolBudget2vf(t *testing.T) {
	requests := 0
	runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		requests++
		if requests > 1 {
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}})
			return
		}
		delta := map[string]any{"tool_calls": []any{
			map[string]any{"index": 0, "id": "c1", "type": "function", "function": map[string]any{"name": "write_file", "arguments": `{"path":"a","content":"a"}`}},
			map[string]any{"index": 1, "id": "c2", "type": "function", "function": map[string]any{"name": "write_file", "arguments": `{"path":"b","content":"b"}`}},
		}}
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": "tool_calls"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 1}})
	}, func(*config.Config) {})
	defer closeServer()
	reason, detail, _ := runner.Run(context.Background(), item, "r1")
	if reason != "done" || detail != "" || item.ToolCalls["write_file"] != 2 || requests != 2 {
		t.Fatalf("reason=%q detail=%q calls=%d requests=%d", reason, detail, item.ToolCalls["write_file"], requests)
	}
}

// Item 3bv: a run is never ended for how long it has been running. The prompt's clock is
// moved seven hours forward between the first request and the second, and the model's
// first reply takes longer than the old one-second floor; the run still ends done.
func TestARunIsNeverEndedForItsLength3bv(t *testing.T) {
	var requests int
	started := time.Now()
	var advanced atomic.Int64
	clock := func() time.Time { return started.Add(time.Duration(advanced.Load())) }
	runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		requests++
		if requests == 1 {
			advanced.Store(int64(7 * time.Hour))
			time.Sleep(1200 * time.Millisecond)
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function", "function": map[string]any{"name": "write_file", "arguments": `{"path":"a","content":"a"}`}}}}, "finish_reason": "tool_calls"}}})
			return
		}
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "still here"}, "finish_reason": "stop"}}})
	}, func(*config.Config) {})
	defer closeServer()
	runner.prompt.now = clock
	reason, detail, _ := runner.Run(context.Background(), item, "r1")
	if reason != "done" || requests != 2 || clock().Sub(started) < 6*time.Hour {
		t.Fatalf("reason=%q detail=%q requests=%d clock advanced %s", reason, detail, requests, clock().Sub(started))
	}
}

func TestRunContinuesPastTheOldTurnCeiling2vf(t *testing.T) {
	var requests int
	runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		requests++
		if requests > 1 {
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}})
			return
		}
		delta := map[string]any{"tool_calls": []any{
			map[string]any{"index": 0, "id": "c1", "type": "function", "function": map[string]any{"name": "write_file", "arguments": `{"path":"a","content":"a"}`}},
		}}
		writeStreamChunk(t, w, map[string]any{
			"choices": []any{map[string]any{"delta": delta, "finish_reason": "tool_calls"}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 1},
		})
	}, func(*config.Config) {})
	defer closeServer()
	reason, _, turns := runner.Run(context.Background(), item, "r1")
	if reason != "done" || turns != 2 || requests != 2 {
		t.Fatalf("reason=%q turns=%d requests=%d", reason, turns, requests)
	}
}
