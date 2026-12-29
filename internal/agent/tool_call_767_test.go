package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/tools"
)

func TestIncompleteCallRecovery767(t *testing.T) {
	for _, issue := range []string{"missing_id", "missing_name", "not_object", "invalid_json", "announced", "unoffered", "exhausted", "empty_args"} {
		t.Run(issue, func(t *testing.T) {
			var count, effects atomic.Int32
			var mu sync.Mutex
			var requests [][]byte
			call := func(i int, id, name, args string) any {
				return map[string]any{"index": i, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": args}}
			}
			runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				mu.Lock()
				requests = append(requests, body)
				mu.Unlock()
				n := count.Add(1)
				if n == 2 && issue != "empty_args" && effects.Load() != 0 {
					t.Error("ran a call from an incomplete batch")
				}
				if n > 3 || effects.Load() > 0 {
					streamReply(t, w, "finished")
					return
				}
				good := call(0, "ok", "write_file", "{}")
				calls := []any{good}
				if n == 1 || issue == "exhausted" {
					id, name, args := "bad", "write_file", `{"private":`
					switch issue {
					case "missing_id":
						id = ""
						args = "{}"
					case "missing_name":
						name = ""
						args = "{}"
					case "not_object":
						args = "[]"
					}
					calls = append(calls, call(1, id, name, args))
					switch issue {
					case "announced":
						calls = nil
					case "unoffered":
						calls = []any{call(0, id, "unavailable", "{}")}
					case "empty_args":
						calls = []any{call(0, id, name, "")}
					}
				}
				writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "delta": map[string]any{"content": "working", "tool_calls": calls}}}})
			}, func(*config.Config) {})
			defer closeServer()
			runner.modelRetryDelays = []time.Duration{0, 0, 0}
			runner.tools = tools.New(queueTraceTool{Tool: &retryWriteTool{}, call: func(context.Context) (string, error) { effects.Add(1); return "done", nil }})
			var faults []map[string]any
			runner.bus.SetSink(func(e events.Event) error {
				if e.Type == "model.tool_call_fault" {
					mu.Lock()
					faults = append(faults, e.Data.(map[string]any))
					mu.Unlock()
				}
				return nil
			})
			reason, detail, _ := runner.Run(t.Context(), item, "fixture")
			mu.Lock()
			defer mu.Unlock()
			expected := issue
			want := 1
			if issue == "exhausted" {
				want = 3
				expected = "invalid_json"
				if reason != "model_error" || !strings.Contains(detail, "fake") || !strings.Contains(detail, "3 attempts") || !strings.Contains(detail, "JSON") || effects.Load() != 0 || len(requests) != 3 {
					t.Fatalf("run %s %s requests %d effects %d", reason, detail, len(requests), effects.Load())
				}
			} else {
				if issue == "empty_args" {
					want = 0
				}
				if reason != "done" || effects.Load() != 1 || len(requests) != want+2 {
					t.Fatalf("run %s %s requests %d effects %d", reason, detail, len(requests), effects.Load())
				}
			}
			if len(faults) != want {
				t.Fatalf("faults %v", faults)
			}
			for i, f := range faults {
				data, _ := json.Marshal(f)
				if f["class"] != "incomplete_tool_call" || f["fault"] != expected || f["argument_bytes"] == nil || bytes.Contains(data, []byte("private")) {
					t.Fatal(string(data))
				}
				if expected == "invalid_json" && (f["name"] != "write_file" || f["position"] != int64(11) || f["json_kind"] != "unexpected_end") {
					t.Fatal(f)
				}
				if i+1 < len(requests) && !bytes.Equal(requests[0], requests[i+1]) {
					t.Fatal("request changed")
				}
			}
		})
	}
}
