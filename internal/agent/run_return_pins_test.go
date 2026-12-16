package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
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

func TestMalformedReplyEndsWithoutAnotherRequest339(t *testing.T) {
	for _, fixture := range []struct{ name, finish, tool, reason, detail string }{
		{"empty", "tool_calls", "", "malformed_turn", "The model started a tool call and sent none"},
		{"unoffered", "tool_calls", "unknown", "malformed_turn", "The model named a tool that is not offered"},
		{"cut", "length", "write_file", "length", "The model's tool call was cut off"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			var mu sync.Mutex
			var requests []string
			runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, request *http.Request) {
				var body json.RawMessage
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				requests = append(requests, string(body))
				attempt := len(requests)
				mu.Unlock()
				delta, finish := map[string]any{}, fixture.finish
				if fixture.tool != "" {
					delta["tool_calls"] = []any{map[string]any{"index": 0, "id": "call", "type": "function", "function": map[string]any{"name": fixture.tool, "arguments": `{}`}}}
				}
				if attempt > 1 {
					delta, finish = map[string]any{"content": "Second answer."}, "stop"
				}
				writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": finish}}})
			}, func(*config.Config) {})
			defer closeServer()
			reason, detail, turns := runner.Run(context.Background(), item, "malformed")
			mu.Lock()
			defer mu.Unlock()
			if len(requests) != 1 || reason != fixture.reason || detail != fixture.detail || turns != 1 || strings.Contains(strings.Join(requests, "\n"), "The previous") {
				t.Fatalf("run=(%q,%q,%d) requests=%d %v", reason, detail, turns, len(requests), requests)
			}
		})
	}
}

func TestRunPreservesReasoningOnlyWhenConfigured339(t *testing.T) {
	type requestBody struct {
		Messages json.RawMessage `json:"messages"`
		Kwargs   map[string]bool `json:"chat_template_kwargs"`
	}
	for _, preserve := range []bool{false, true} {
		captured := make(chan requestBody, 1)
		runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, request *http.Request) {
			var wire requestBody
			if err := json.NewDecoder(request.Body).Decode(&wire); err != nil {
				t.Error(err)
				return
			}
			select {
			case captured <- wire:
			default:
				t.Error("unexpected extra model request")
			}
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "Done."}, "finish_reason": "stop"}}})
		}, func(*config.Config) {})
		connection, _ := runner.connection("main")
		connection.Model, connection.Reasoning.Control, connection.Reasoning.Preserve = "Qwen3.8-example", "chat_template_kwargs", preserve
		item.Append(events.Message{ID: "prior", Role: "assistant", Category: "history", Content: "Earlier answer.", Reasoning: "Earlier thought."})
		reason, _, _ := runner.Run(context.Background(), item, "preserve")
		closeServer()
		if len(captured) != 1 {
			t.Fatalf("preserve=%t did not receive a request, stop=%s", preserve, reason)
		}
		wire := <-captured
		flag, present := wire.Kwargs["preserve_thinking"]
		prior := strings.Contains(string(wire.Messages), "Earlier thought.")
		if reason != "done" || !present || flag != preserve || prior != preserve {
			t.Errorf("preserve=%t wire=%t present=%t prior=%t stop=%s", preserve, flag, present, prior, reason)
		}
	}
}

func TestUncoveredModelAnswerReturnsPinWholeRequestsAndEvents2uf(t *testing.T) {
	type answer struct {
		finish string
		text   string
		tool   string
		name   string
	}
	// item 36s: the budget events carry the one-eighth reserve (4,096 at 32,768, ceiling 28,672); the requests are unchanged
	tests := []struct {
		name, reason, want string
		answers            []answer
	}{
		// The exact wire pins include the tool effect descriptions and their budget, and the
		// connection a new install makes (item 36j: it keeps reasoning between turns).
		{name: "empty tool turn", reason: "malformed_turn", answers: []answer{{finish: "tool_calls"}}, want: "6c0477af4ae4c50267013dfc51ac49a695a0f280004ea740849a9410b6aa199d"},
		{name: "truncated tool", reason: "length", answers: []answer{{finish: "length", tool: "c1", name: "write_file"}}, want: "1a61294a75dcfc3301709c377f623cd17c07777f0a941cccd5146afc6024af24"},
		{name: "unoffered tool", reason: "malformed_turn", answers: []answer{{finish: "tool_calls", tool: "c1", name: "unknown"}}, want: "4211a439012a60c2c885d853c11924b6e789c42bb5f4901eb078d25777792db7"},
		{name: "truncated final answer", reason: "length", answers: []answer{{finish: "length", text: "partial answer"}}, want: "8e355ef098ff1840abcfbde5623c81ee13af52dff6071e56cf962d0b44385b51"},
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
			}, func(cfg *config.Config) {
				// The pinned requests use an existing connection with its saved preset.
				cfg.Connections[0].Sampling = config.DefaultSampling()
			})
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
			if key == "duration_ms" || key == "request_first_ms" || key == "ms" {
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
