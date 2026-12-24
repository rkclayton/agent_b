package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

// orderFixture runs one parent turn whose model asks for the given delegate
// calls in a single reply, with the helper replaced by run.
func orderFixture(t *testing.T, calls []map[string]any, run tools.DelegateRunner) (*session.Session, []string) {
	t.Helper()
	var requests atomic.Int32
	var mu sync.Mutex
	var toolResults []string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if requests.Add(1) == 1 {
			list := []any{}
			for index, args := range calls {
				encoded, _ := json.Marshal(args)
				list = append(list, map[string]any{"index": index, "id": "call-" + string(rune('a'+index)), "type": "function", "function": map[string]any{"name": "delegate", "arguments": string(encoded)}})
			}
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": list}, "finish_reason": "tool_calls"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
			return
		}
		mu.Lock()
		if len(toolResults) == 0 {
			for _, message := range request.Messages {
				if message.Role == "tool" {
					text, _ := message.Content.(string)
					toolResults = append(toolResults, text)
				}
			}
		}
		mu.Unlock()
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
	}))
	t.Cleanup(model.Close)
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Context.Accounting, cfg.Approval.Mode = "estimated", config.ApprovalModeBoundaryOnly
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
	connection.Capabilities.NCtx, connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = 32768, true, true
	cfg.Connections = []config.Connection{connection}
	delegate := tools.NewDelegate()
	delegate.SetRunner(run)
	runner := NewRunner(events.NewBus(), tools.New(delegate), &PromptRenderer{text: "system"}, func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }, func() config.Config { return cfg })
	item := &session.Session{ID: "main", ConnectionID: "main", Workspace: root, Runnable: true, ToolsEnabled: map[string]bool{"delegate": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	item.Append(events.Message{ID: "u1", Role: "user", Content: "work", Category: "history"})
	if reason, detail, _ := runner.Run(context.Background(), item, "r1"); reason != "done" {
		t.Fatalf("run: %s %s", reason, detail)
	}
	mu.Lock()
	defer mu.Unlock()
	return item, append([]string(nil), toolResults...)
}

func TestWriteHelpersRunAlongsideTheirBatch3ae(t *testing.T) {
	t.Run("reader runs while writer is pending", func(t *testing.T) {
		read := make(chan struct{})
		item, results := orderFixture(t, []map[string]any{{"task": "write it", "write": true}, {"task": "read it"}}, func(ctx context.Context, parent *session.Session, request tools.DelegateRequest) (tools.DelegateResult, error) {
			path := filepath.Join(parent.Snapshot().Workspace, "out.txt")
			if request.Write {
				select {
				case <-read:
				case <-time.After(2 * time.Second):
					return tools.DelegateResult{}, errors.New("reader was blocked by writer")
				}
				if err := os.WriteFile(path, []byte("new"), 0o600); err != nil {
					return tools.DelegateResult{}, err
				}
				return tools.DelegateResult{Summary: "wrote", Applied: []string{"out.txt"}}, nil
			}
			_, err := os.Stat(path)
			close(read)
			if !os.IsNotExist(err) {
				return tools.DelegateResult{}, errors.New("reader ran after writer")
			}
			return tools.DelegateResult{Summary: "read before writer"}, nil
		})
		evidence, _ := json.Marshal(item.MessagesCopy())
		if len(results) != 2 || !strings.Contains(results[1], "started: read it") || !strings.Contains(string(evidence), "read before writer") || !strings.Contains(string(evidence), "applied whole: out.txt") {
			t.Fatalf("results=%q evidence=%s", results, evidence)
		}
	})
	t.Run("a collision reports the file while other helpers continue", func(t *testing.T) {
		var readerRan atomic.Bool
		item, results := orderFixture(t, []map[string]any{{"task": "write it", "write": true}, {"task": "read it"}}, func(ctx context.Context, parent *session.Session, request tools.DelegateRequest) (tools.DelegateResult, error) {
			if request.Write {
				return tools.DelegateResult{Summary: "wrote", Collided: []string{"out.txt"}, Scratch: "kept"}, nil
			}
			readerRan.Store(true)
			return tools.DelegateResult{Summary: "read"}, nil
		})
		evidence, _ := json.Marshal(item.MessagesCopy())
		if !readerRan.Load() || len(results) != 2 || !strings.Contains(string(evidence), "collided: out.txt") {
			t.Fatalf("ran=%v results=%q", readerRan.Load(), results)
		}
	})
	t.Run("a failed writer delivers its failure and leaves its sibling running", func(t *testing.T) {
		var readerRan atomic.Bool
		item, results := orderFixture(t, []map[string]any{{"task": "write it", "write": true}, {"task": "read it"}}, func(ctx context.Context, parent *session.Session, request tools.DelegateRequest) (tools.DelegateResult, error) {
			if request.Write {
				return tools.DelegateResult{}, errors.New("helper failed")
			}
			readerRan.Store(true)
			return tools.DelegateResult{Summary: "read"}, nil
		})
		evidence, _ := json.Marshal(item.MessagesCopy())
		if !readerRan.Load() || len(results) != 2 || !strings.Contains(string(evidence), "helper failed") {
			t.Fatalf("ran=%v results=%q", readerRan.Load(), results)
		}
	})
	t.Run("independent readers overlap", func(t *testing.T) {
		var active, peak atomic.Int32
		_, results := orderFixture(t, []map[string]any{{"task": "one"}, {"task": "two"}}, func(ctx context.Context, parent *session.Session, request tools.DelegateRequest) (tools.DelegateResult, error) {
			now := active.Add(1)
			for {
				old := peak.Load()
				if now <= old || peak.CompareAndSwap(old, now) {
					break
				}
			}
			time.Sleep(200 * time.Millisecond)
			active.Add(-1)
			return tools.DelegateResult{Summary: request.Task}, nil
		})
		if peak.Load() != 2 || len(results) != 2 {
			t.Fatalf("peak=%d results=%q", peak.Load(), results)
		}
	})
}
