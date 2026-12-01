package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	toolpkg "harness/internal/tools"
)

type runPinTool string

func (p runPinTool) Name() string         { return string(p) }
func (runPinTool) Description() string    { return "pin" }
func (runPinTool) Schema() map[string]any { return map[string]any{"type": "object"} }
func (runPinTool) Call(context.Context, *session.Session, map[string]any) (string, error) {
	return "ok", nil
}

func TestUncoveredModelAnswerReturnsPinWholeRequestsAndEvents2uf(t *testing.T) {
	type answer struct {
		finish string
		text   string
		tool   string
		name   string
	}
	tests := []struct {
		name, reason, want string
		answers            []answer
	}{
		{name: "malformed twice", reason: "malformed_turn", answers: []answer{{finish: "tool_calls"}, {finish: "tool_calls"}}, want: "c32367ceb055a03f08b7e9ad0b8b8add3b9406726b36acdb615012e564dbf464"},
		{name: "truncated tool twice", reason: "length", answers: []answer{{finish: "length", tool: "c1", name: "write_file"}, {finish: "length", tool: "c2", name: "write_file"}}, want: "ac1a4e860ffda3d613f9dae5c0c7cd309fc91b2aa219aabccb78e484e6372a7f"},
		{name: "truncated retry changes tool", reason: "length", answers: []answer{{finish: "length", tool: "c1", name: "write_file"}, {finish: "tool_calls", tool: "c2", name: "read_file"}}, want: "8d9ffbf2be64ca5762c8cde0121f3059605036108ad9ef90f6b9abeea7a67429"},
		{name: "truncated final answer", reason: "length", answers: []answer{{finish: "length", text: "partial answer"}}, want: "7b6c3226ccab6a3d02c91a6d8f045520185bed65589531b36e9850ed9cd07630"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			requests := []any{}
			index := 0
			runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, request *http.Request) {
				var body any
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				mu.Lock()
				requests = append(requests, body)
				answer := test.answers[min(index, len(test.answers)-1)]
				index++
				mu.Unlock()
				delta := map[string]any{"content": answer.text}
				if answer.tool != "" {
					delta["tool_calls"] = []any{map[string]any{"index": 0, "id": answer.tool, "type": "function", "function": map[string]any{"name": answer.name, "arguments": `{}`}}}
				}
				writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": answer.finish}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 1}})
			}, func(cfg *config.Config) {})
			defer closeServer()
			runner.tools = toolpkg.New(runPinTool("write_file"), runPinTool("read_file"))
			item.ToolsEnabled["read_file"] = true
			journal := []events.Event{}
			bus := events.NewBus()
			bus.SetSink(func(event events.Event) error {
				event.TS, event.Seq = "", 0
				event.Data = stableRunPinValue(event.Data)
				event.Body = stableRunPinValue(event.Body)
				journal = append(journal, event)
				return nil
			})
			runner.bus = bus
			reason, _, _ := runner.Run(context.Background(), item, "pin-run")
			if reason != test.reason {
				t.Fatalf("reason=%q, want %q", reason, test.reason)
			}
			encoded, err := json.Marshal(struct {
				Requests []any          `json:"requests"`
				Events   []events.Event `json:"events"`
			}{requests, journal})
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(encoded)
			got := hex.EncodeToString(digest[:])
			if got != test.want {
				t.Logf("whole requests and events: %s", encoded)
				t.Fatalf("whole requests and events digest=%s want=%s", got, test.want)
			}
		})
	}
}

func stableRunPinValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if key == "duration_ms" || key == "ms" {
				continue
			}
			if key == "host" {
				out[key] = "stand-in"
				continue
			}
			out[key] = stableRunPinValue(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = stableRunPinValue(item)
		}
		return out
	default:
		return value
	}
}
