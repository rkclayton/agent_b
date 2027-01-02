package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestBinaryCommandAndRestoredResult(t *testing.T) {
	for _, old := range []bool{false, true} {
		t.Run(fmt.Sprintf("restored=%t", old), func(t *testing.T) {
			root := t.TempDir()
			cfg := config.Defaults(root)
			cfg.Context.Accounting = "estimated"
			command := "head -c 200000 /dev/zero"
			if runtime.GOOS == "windows" {
				command = "[Console]::OpenStandardOutput().Write([byte[]]::new(200000),0,200000)"
			} else {
				cfg.Shell.Command = []string{"sh", "-c"}
			}
			args, _ := json.Marshal(map[string]string{"command": command})
			var calls atomic.Int32
			var answer atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []struct {
						Role    string
						Content any
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if calls.Add(1) == 1 && !old {
					writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call", "type": "function", "function": map[string]any{"name": "shell", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
					return
				}
				for _, m := range body.Messages {
					if m.Role != "tool" {
						continue
					}
					text := fmt.Sprint(m.Content)
					if strings.ContainsRune(text, 0) || !strings.Contains(text, "binary output") || len(text) > 1000 {
						t.Errorf("unsafe tool result (%d bytes): %.90q", len(text), text)
						http.Error(w, "unsafe", 400)
						return
					}
					if old && (!strings.Contains(text, "before") || !strings.Contains(text, "after")) {
						t.Errorf("lost surrounding text: %s", text)
					}
					answer.Store(true)
				}
				writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}})
			}))
			defer server.Close()
			c := &cfg.Connections[0]
			c.BaseURL, c.Model = server.URL, "fixture"
			c.Context.NCtx, c.Context.ReserveOutput = 196608, 24576
			c.Capabilities.Streaming, c.Capabilities.ToolCalls = true, true
			bus := newCapturedBus()
			runner := NewRunner(bus.Bus, tools.New(tools.NewShell(cfg.Shell)), &PromptRenderer{text: "system"}, cfg.Connection, func() config.Config { return cfg })
			s := &session.Session{ID: "demo", Workspace: root, ConnectionID: c.ID, Runnable: true, ToolsEnabled: map[string]bool{"shell": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
			s.Append(events.Message{ID: "task", Role: "user", Content: "Check the output."})
			original := strings.Repeat("\x00", 200000)
			if old {
				original = "before\n" + strings.Repeat("\x00", 229459) + strings.Repeat("x", 7966) + "\nafter"
				journal := filepath.Join(root, "old.jsonl")
				wire, _ := json.Marshal(events.Message{ID: "result", Role: "tool", Name: "shell", ToolCallID: "call", Content: original, Category: "results"})
				if err := os.WriteFile(journal, wire, 0600); err != nil {
					t.Fatal(err)
				}
				var replay events.Message
				data, err := os.ReadFile(journal)
				if err != nil || json.Unmarshal(data, &replay) != nil {
					t.Fatal("replay")
				}
				s.Append(events.Message{ID: "step", Role: "assistant", ToolCalls: []events.ToolCall{{ID: "call", Name: "shell", Arguments: string(args)}}}, replay, events.Message{ID: "next", Role: "user", Content: "Continue"})
				t.Cleanup(func() {
					data, e := os.ReadFile(journal)
					if e != nil || string(data) != string(wire) {
						t.Error("journal changed")
					}
				})
			}
			reason, detail, _ := runner.Run(t.Context(), s, "run")
			if reason != "done" || !answer.Load() {
				t.Fatalf("%s %.120s calls=%d", reason, detail, calls.Load())
			}
			for _, e := range bus.Recent(s.ID) {
				if e.Type == events.ToolResult {
					b, _ := json.Marshal(e.Data)
					if strings.Contains(string(b), `\u0000`) {
						t.Error("raw bytes in chat event")
					}
				}
			}
			data, err := os.ReadFile(filepath.Join(s.ToolResultDirectory(), "results-1.txt"))
			if err != nil || string(data) != original {
				t.Fatalf("saved %d of %d bytes: %v", len(data), len(original), err)
			}
		})
	}
}

func TestCountedRefusalRebuildsOnce(t *testing.T) {
	for _, twice := range []bool{false, true} {
		t.Run(fmt.Sprint(twice), func(t *testing.T) {
			var calls, summaries atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Stream   bool
					Messages []json.RawMessage
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
					http.NotFound(w, r)
					return
				}
				if !req.Stream {
					summaries.Add(1)
					_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "DONE: checked\nNEXT: continue\nFILES CHANGED: none\nOPEN QUESTIONS: none\nRULES:\n"}, "finish_reason": "stop"}}})
					return
				}
				n := calls.Add(1)
				if n == 1 || twice {
					if twice {
						http.Error(w, `{"error":{"type":"exceed_context_size_error","message":"request (268636 tokens) exceeds the available context size (196608 tokens), try increasing it"}}`, 400)
					} else {
						http.Error(w, `{"error":{"code":400,"type":"exceed_context_size_error","message":"Input too long","n_prompt_tokens":268636,"n_ctx":196608}}`, 400)
					}
					return
				}
				writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "continued"}, "finish_reason": "stop"}}})
			}))
			defer server.Close()
			runner, s, bus := templateRunnerReserve(t, &templateServer{server: server}, 8192)
			cfg := runner.cfg()
			cfg.Context.Accounting = "estimated"
			cfg.Connections[0].Context.NCtx = 196608
			cfg.Connections[0].Context.ReserveOutput = 24576
			runner.cfg = func() config.Config { return cfg }
			runner.connection = cfg.Connection
			for i := 0; i < 12; i++ {
				s.Append(events.Message{ID: fmt.Sprint("u", i), Role: "user", Content: "old", Turn: i + 1, Tokens: 5}, events.Message{ID: fmt.Sprint("a", i), Role: "assistant", Content: strings.Repeat("prior work ", 240), Turn: i + 1, Tokens: 740})
			}
			s.Append(events.Message{ID: "now", Role: "user", Content: "Continue", Turn: 13, Tokens: 3})
			reason, detail, _ := runner.Run(t.Context(), s, "run")
			attempts := summaryAttempts(bus, s.ID)
			if len(attempts) != 1 || attempts[0].EstimatedPromptTokens != 268636 || attempts[0].Estimated {
				t.Errorf("unexpected count: %+v", attempts)
			}
			if calls.Load() != 2 || summaries.Load() != 1 || len(attempts) != 1 || (!twice && reason != "done") || (twice && (reason != "model_error" || !strings.Contains(detail, "268636"))) {
				t.Fatalf("calls %d summaries %d %s %.200s", calls.Load(), summaries.Load(), reason, detail)
			}
		})
	}
}
