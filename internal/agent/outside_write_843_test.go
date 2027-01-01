package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/quietproc"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestAskFileMutation843(t *testing.T) {
	for _, kind := range []string{"create", "replace", "edit"} {
		for _, scope := range []string{"deny", "once", "session", "inside", "allowed", "skip", "relative", "alias", "link"} {
			t.Run(kind+"/"+scope, func(t *testing.T) {
				root := t.TempDir()
				workspace, external := filepath.Join(root, "work"), filepath.Join(root, "other")
				if err := os.Mkdir(workspace, 0700); err != nil {
					t.Fatal(err)
				}
				cfg := config.Defaults(workspace)
				cfg.Approval.Mode = config.ApprovalModeBoundaryOnly
				if scope == "allowed" {
					cfg.Shell.TrustedFolders = []config.TrustedFolder{{Path: external}}
				}
				if scope == "inside" {
					external = workspace
				}
				target := filepath.Join(external, "sub", "file.txt")
				path := target
				if scope == "relative" {
					path = filepath.Join("..", "other", "sub", "file.txt")
				}
				if scope == "alias" {
					path = `~\Agent_b\sub\file.txt`
				}
				if scope == "link" {
					if err := os.MkdirAll(external, 0700); err != nil {
						t.Fatal(err)
					}
					link := filepath.Join(workspace, "linked")
					if runtime.GOOS == "windows" {
						if out, err := quietproc.Quiet(exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", link, external)).CombinedOutput(); err != nil {
							t.Fatalf("junction: %v %s", err, out)
						}
					} else if err := os.Symlink(external, link); err != nil {
						t.Fatal(err)
					}
					path = filepath.Join(link, "sub", "file.txt")
				}
				if kind != "create" || scope == "allowed" {
					if err := os.MkdirAll(external, 0700); err != nil {
						t.Fatal(err)
					}
				}
				if kind != "create" {
					if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				bus := events.NewBus()
				ch, unsub := bus.Subscribe()
				defer unsub()
				files := tools.NewFileBoundary()
				files.Configure(cfg)
				coord := tools.NewFileCoordinator(session.NewWorkspaceRegistry(), func(string) string { return "chat" }, bus)
				runner := NewRunner(bus, tools.New(files.Wrap(tools.NewWriteFile(coord)), files.Wrap(tools.NewEditFile(coord))), nil, nil, func() config.Config { return cfg })
				item := &session.Session{ID: "chat", Workspace: workspace, OperatorRoot: external, Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"write_file": true, "edit_file": true}, LastSeen: map[string]time.Time{}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
				if scope == "skip" {
					runner.gate.SetPermissions(item, "skip")
				}
				name := "write_file"
				args := map[string]any{"path": path, "content": "new"}
				if kind == "edit" {
					name = "edit_file"
					args = map[string]any{"path": path, "old_string": "old", "new_string": "new"}
				}
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				unchanged := func() {
					if kind == "create" {
						if _, err := os.Stat(filepath.Dir(target)); !os.IsNotExist(err) {
							t.Fatal("created a directory before consent")
						}
					} else if body, err := os.ReadFile(target); err != nil || string(body) != "old" {
						t.Fatal("changed bytes before consent")
					}
				}
				call := func(id string, ask bool) tools.CallOutcome {
					done := make(chan tools.CallOutcome, 1)
					go func() { done <- runner.executeTool(ctx, item, "run", id, name, args) }()
					seen := false
					for {
						select {
						case event := <-ch:
							if event.Type != events.ApprovalRequired {
								continue
							}
							if !ask || seen {
								t.Fatal("unexpected card")
							}
							card := event.Data.(map[string]any)["args"].(map[string]any)
							if card["outside_folder_card"] != true || card["path"] != path {
								t.Fatal("wrong card", card)
							}
							unchanged()
							seen = true
							decision := scope
							if scope == "relative" || scope == "alias" || scope == "link" {
								decision = "once"
							}
							if err := runner.gate.Decide(item.ID, id+":operator", decision); err != nil {
								t.Fatal(err)
							}
						case out := <-done:
							if ask && !seen {
								t.Fatalf("no card, ok=%t", out.OK)
							}
							return out
						case <-ctx.Done():
							t.Fatal(ctx.Err())
						}
					}
				}
				out := call("first", scope != "inside" && scope != "allowed" && scope != "skip")
				if scope == "deny" {
					if out.OK {
						t.Fatal("denial ignored")
					}
					unchanged()
					return
				}
				if !out.OK {
					t.Fatal(out.Content)
				}
				if body, err := os.ReadFile(target); err != nil || string(body) != "new" {
					t.Fatalf("write %q %v", body, err)
				}
				if scope == "session" {
					if kind == "edit" {
						args["old_string"] = "new"
						args["new_string"] = "again"
					} else {
						args["content"] = "again"
					}
					if out = call("second", false); !out.OK {
						t.Fatal(out.Content)
					}
				}
			})
		}
	}
}
