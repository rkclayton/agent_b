package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/quietproc"
	"harness/internal/session"
	"harness/internal/tools"
)

// Seed a one-commit shallow fixture with the actual checkout's commit object.
// No user configuration, work tree or repository history is copied.
func helperGitHead(t *testing.T, root string) string {
	t.Helper()
	git := func(dir string, input []byte, args ...string) []byte {
		cmd := quietproc.Quiet(exec.Command("git", args...))
		cmd.Dir = dir
		cmd.Stdin = bytes.NewReader(input)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %s: %v", args[0], err)
		}
		return out
	}
	commit := git("", nil, "cat-file", "commit", "HEAD")
	git(root, nil, "init", "--quiet")
	id := strings.TrimSpace(string(git(root, commit, "hash-object", "-t", "commit", "-w", "--stdin")))
	for _, file := range []string{"HEAD", "shallow"} {
		if err := os.WriteFile(filepath.Join(root, ".git", file), []byte(id+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func TestHelperPlanNetwork(t *testing.T) {
	for _, write := range []bool{false, true} {
		t.Run(map[bool]string{true: "writing", false: "reading"}[write], func(t *testing.T) {
			root := t.TempDir()
			var sent, turn atomic.Int32
			talk := tools.TalkToAgent{On: func() bool { return true }, Send: func(context.Context, *session.Session, string, string, []string) (string, error) {
				sent.Add(1)
				return "sent", nil
			}}
			head := ""
			if write {
				head = helperGitHead(t, root)
			}
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Tools    []struct{ Function struct{ Name string } }
					Messages []struct {
						Role    string
						Content any
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				names := []string{}
				for _, tool := range request.Tools {
					names = append(names, tool.Function.Name)
				}
				expected := "read_file"
				if write {
					expected += ",shell"
				}
				if strings.Join(names, ",") != expected {
					t.Errorf("offered %v, want %s", names, expected)
				}
				delta := map[string]any{}
				finish := "tool_calls"
				switch turn.Add(1) {
				case 1:
					delta["tool_calls"] = []any{map[string]any{"index": 0, "id": "bad", "type": "function", "function": map[string]any{"name": "talk_to_agent", "arguments": `{"agent":"peer","message":"test"}`}}}
				case 2:
					body, _ := json.Marshal(request.Messages)
					if !bytes.Contains(body, []byte("talk_to_agent: name was not offered")) {
						t.Error("helper did not receive the refusal")
					}
					if write {
						delta["tool_calls"] = []any{map[string]any{"index": 0, "id": "git", "type": "function", "function": map[string]any{"name": "shell", "arguments": `{"command":"git log -1 --format=%H; git rev-parse --show-toplevel"}`}}}
					} else {
						finish = "stop"
						delta["content"] = "Done"
					}
				default:
					body, _ := json.Marshal(request.Messages)
					if !bytes.Contains(body, []byte(head)) || !bytes.Contains(body, []byte("agentb-helper-")) {
						t.Error("git log did not return the fixture HEAD from the helper copy")
					}
					finish = "stop"
					delta["content"] = "Done"
				}
				writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": finish}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
			}))
			defer model.Close()
			cfg := config.Defaults(t.TempDir())
			cfg.Context.Accounting, cfg.Approval.Mode = "estimated", config.ApprovalModeBoundaryOnly
			c := cfg.Connections[0]
			c.ID, c.BaseURL, c.Model = "main", model.URL, "fixture"
			c.Capabilities.NCtx, c.Capabilities.Streaming, c.Capabilities.ToolCalls = 32768, true, true
			c.Context.NCtx, c.Context.ReserveOutput = 32768, 2048
			cfg.Connections = []config.Connection{c}
			if runtime.GOOS != "windows" {
				cfg.Shell.Command = []string{"sh", "-c"}
			}
			registry := tools.New(tools.NewReadFile(cfg.Tools.ReadFile), tools.NewShell(cfg.Shell), talk)
			bus := events.NewBus()
			runner := NewRunner(bus, registry, &PromptRenderer{text: "system", delegate: "helper"}, cfg.Connection, func() config.Config { return cfg })
			runner.SetDelegateFileCoordinator(tools.NewFileCoordinator(session.NewWorkspaceRegistry(), func(id string) string { return id }, bus))
			parent := &session.Session{ID: "chat", ConnectionID: "main", Workspace: root, Scratch: true, Runnable: true, Run: session.RunState{RunID: "run", Status: "running"}, ToolsEnabled: map[string]bool{"read_file": true, "shell": true}}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, err := runner.runDelegate(ctx, parent, tools.DelegateRequest{Task: "Check the workspace", Write: write})
			if err != nil {
				t.Fatal(err)
			}
			child := &session.Session{Role: "e", ParentSessionID: parent.ID, IsolatedHelper: write}
			forced := registry.CallDetailed(ctx, child, talk.Name(), map[string]any{})
			if sent.Load() != 0 || forced.OK || !strings.Contains(forced.Content, "not available") {
				t.Errorf("sent=%d forced=%+v", sent.Load(), forced)
			}
			if turn.Load() < 2 || write && turn.Load() != 3 {
				t.Errorf("turns=%d", turn.Load())
			}
			if _, ok := registry.Call(ctx, parent, talk.Name(), map[string]any{}); !ok || sent.Load() != 1 {
				t.Error("ordinary chat did not send exactly once")
			}
		})
	}
}

func TestDelegateDescriptionSize(t *testing.T) {
	d := tools.NewDelegate()
	field := d.Schema()["properties"].(map[string]any)["write"].(map[string]any)["description"].(string)
	if estimatedTokenCount(d.Description()) > 245 || estimatedTokenCount(d.Description())+estimatedTokenCount(field) > 262 {
		t.Error("helper guidance grew")
	}
	for _, text := range []string{field, d.Description()} {
		for _, term := range []string{"write true", "commands", "git log", "scripts", "file changes", "only reads files"} {
			if !strings.Contains(strings.ToLower(text), term) {
				t.Errorf("missing %s", term)
			}
		}
	}
	t.Logf("description %d, write %d estimated tokens", estimatedTokenCount(d.Description()), estimatedTokenCount(field))
}
