package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

// outcomeFixture: a helper that reads part of one file, fails to open
// another, then answers with a narrative that claims more than it checked.
func outcomeFixture(t *testing.T, hang bool, writeFile bool) (*Runner, *session.Session, *events.Bus) {
	t.Helper()
	var calls atomic.Int32
	root := t.TempDir()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			list := []any{
				map[string]any{"index": 0, "id": "part", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"notes.txt","line":1,"lines":2}`}},
				map[string]any{"index": 1, "id": "missing", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"absent.txt"}`}},
			}
			if writeFile {
				list = append(list, map[string]any{"index": 2, "id": "change", "type": "function", "function": map[string]any{"name": "write_file", "arguments": `{"path":"notes.txt","content":"helper version"}`}})
			}
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": list}, "finish_reason": "tool_calls"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
		default:
			if writeFile {
				// the parent edits the same file while the helper is still working
				_ = os.WriteFile(filepath.Join(root, "notes.txt"), []byte("parent version"), 0o600)
			}
			if hang {
				select {
				case <-r.Context().Done():
				case <-time.After(4 * time.Second):
				}
				return
			}
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "I verified every file in the folder."}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
		}
	}))
	t.Cleanup(model.Close)
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("one\ntwo\nthree\nfour\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(t.TempDir())
	cfg.Context.Accounting, cfg.Approval.Mode = "estimated", config.ApprovalModeBoundaryOnly
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
	connection.Capabilities.NCtx, connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = 32768, true, true
	connection.Context.NCtx, connection.Context.ReserveOutput = 32768, 2048
	cfg.Connections = []config.Connection{connection}
	bus := events.NewBus()
	coordinator := tools.NewFileCoordinator(session.NewWorkspaceRegistry(), func(id string) string { return id }, bus)
	runner := NewRunner(bus, tools.New(tools.NewReadFile(cfg.Tools.ReadFile), tools.NewWriteFile(coordinator)), &PromptRenderer{text: "system", delegate: "helper"}, func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }, func() config.Config { return cfg })
	runner.SetDelegateFileCoordinator(coordinator)
	parent := &session.Session{ID: "chat", ConnectionID: "main", Workspace: root, Runnable: true, Run: session.RunState{RunID: "run", Status: "running"}, ToolsEnabled: map[string]bool{"read_file": true, "write_file": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	return runner, parent, bus
}

// 2rt check 13: the parent's result is built from recorded tool activity —
// the part of one file read, the file that failed — and states the settled
// outcome for success, failure (cancellation here) and write collision; the
// status event agrees, and a later helper in the same chat can start from it
// while another chat cannot.
func TestHelperResultIsWhatItChecked2rt13(t *testing.T) {
	runner, parent, bus := outcomeFixture(t, false, false)
	stream, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	result, err := runner.runDelegate(context.Background(), parent, tools.DelegateRequest{Task: "check the notes"})
	if err != nil {
		t.Fatal(err)
	}
	evidence := result.Evidence()
	for _, want := range []string{"outcome: done", "read_file notes.txt lines 1-2 (ok)", "read_file absent.txt (failed)", "2 tool calls", "helper: " + result.Ref, "helper's own words:\nI verified every file"} {
		if !strings.Contains(evidence, want) {
			t.Fatalf("evidence lacks %q:\n%s", want, evidence)
		}
	}
	final := ""
	for deadline := time.After(2 * time.Second); final == ""; {
		select {
		case event := <-stream:
			if event.Type == events.DelegatedUsage {
				if data, _ := event.Data.(map[string]any); data["status"] != "running" {
					final, _ = data["status"].(string)
				}
			}
		case <-deadline:
			t.Fatal("no final helper status")
		}
	}
	if final != tools.DelegateDone {
		t.Fatalf("final status %q", final)
	}
	// a later helper starts from the earlier one's checked findings; another chat cannot name it
	if text, err := runner.helperEvidence(parent.ID, []string{result.Ref}); err != nil || !strings.Contains(text, "notes.txt lines 1-2") {
		t.Fatalf("evidence for a later helper: %q %v", text, err)
	}
	if _, err := runner.helperEvidence("another-chat", []string{result.Ref}); err == nil {
		t.Fatal("another chat named this chat's helper")
	}

	// cancellation: the outcome says so and keeps what was checked
	runner, parent, _ = outcomeFixture(t, true, false)
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	cancelled := time.Now()
	result, err = runner.runDelegate(ctx, parent, tools.DelegateRequest{Task: "check the notes"})
	t.Logf("cancelled helper returned after %s", time.Since(cancelled))
	if err == nil || result.Outcome != tools.DelegateCancelled || len(result.Checks) != 2 || !strings.Contains(result.Evidence(), "outcome: cancelled") {
		t.Fatalf("cancelled: %+v err=%v", result, err)
	}

	// write collision: the parent changed the file while the helper worked
	runner, parent, _ = outcomeFixture(t, false, true)
	result, err = runner.runDelegate(context.Background(), parent, tools.DelegateRequest{Task: "change the notes", Write: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != tools.DelegateCollided || !strings.Contains(result.Evidence(), "not applied; collided: notes.txt") {
		t.Fatalf("collision: %+v", result)
	}
	if data, _ := os.ReadFile(filepath.Join(parent.Workspace, "notes.txt")); string(data) != "parent version" {
		t.Fatalf("the parent's edit was overwritten: %q", data)
	}
}
