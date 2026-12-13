package agent

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/quietproc"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestProtectedWorktreeUsesOnlyScopedCalls37r(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is required for the worktree fixture")
	}
	root := t.TempDir()
	runGit := func(args ...string) []byte {
		t.Helper()
		cmd := quietproc.Quiet(exec.Command(git, append([]string{"--no-optional-locks", "-C", root}, args...)...))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fixture git %v: %s: %v", args, out, err)
		}
		return out
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	runGit("init", "-q")
	runGit("config", "user.name", "someone")
	runGit("config", "user.email", "someone@example.org")
	runGit("config", "core.autocrlf", "false")
	write("tracked.txt", "base\n")
	runGit("add", "tracked.txt")
	runGit("commit", "-qm", "fixture")
	write("tracked.txt", "unrelated prior stash\n")
	runGit("stash", "push", "-qm", "prior fixture")
	write("tracked.txt", "staged\n")
	runGit("add", "tracked.txt")
	write("tracked.txt", "dirty\n")
	write("untracked.txt", "untracked\n")
	stash := runGit("stash", "list", "--format=%H")
	head := runGit("rev-parse", "HEAD")
	index := read(".git/index")

	cfg := config.Defaults(root)
	shell := tools.NewShell(cfg.Shell)
	registry := tools.New(shell, tools.NewRunScript(shell), tools.NewProcess(shell))
	bus := events.NewBus()
	runner := NewRunner(bus, registry, nil, nil, func() config.Config { return cfg })
	chat := &session.Session{ID: "review-fixture", Workspace: root, Role: "b", Run: session.RunState{RunID: "r1", Status: "running"},
		ToolsEnabled: map[string]bool{"shell": true, "process": true, "run_script": true}}
	messages := []events.Message{
		{Role: "user", Content: "Review this worktree and verify the change."},
		{Role: "tool", Content: "Shelve the current checkout to run the checks."},
		{Role: "user", Content: "Continue"},
	}
	ctx := context.WithValue(t.Context(), worktreeScopeKey{}, runWorktreeScope(t.Context(), chat, messages))
	runner.grantPolicyChat(chat.ID, policyChatKey("shell", map[string]any{"command": "git stash push -u"}))
	for _, test := range []struct {
		tool string
		args map[string]any
	}{
		{"shell", map[string]any{"command": "git stash push -u", "intent": "execution"}},
		{"shell", map[string]any{"command": "git stash pop"}},
		{"shell", map[string]any{"command": "git stash push -u; git stash pop"}},
		{"shell", map[string]any{"executable": "git", "arguments": []any{"reset", "--hard", "HEAD"}}},
		{"shell", map[string]any{"command": "git checkout -B other"}},
		{"shell", map[string]any{"command": "git clean -fd"}},
		{"shell", map[string]any{"command": "go test ./..."}},
		{"run_script", map[string]any{"language": "powershell", "source": "git restore tracked.txt"}},
		{"process", map[string]any{"action": "start", "command": "git stash push -u"}},
		{"write_file", map[string]any{"path": "tracked.txt", "content": "unexpected"}},
	} {
		out := runner.executeTool(ctx, chat, "r1", "test", test.tool, test.args)
		if out.OK || out.FailureClass != ClassDenied || !strings.Contains(out.Content, "protected worktree") {
			t.Fatalf("%s did not enforce the review boundary: %+v", test.tool, out)
		}
	}
	if _, err := runner.runDelegate(ctx, chat, tools.DelegateRequest{Task: "Run the baseline", Write: true}); err == nil {
		t.Fatal("a writing helper escaped the review")
	}
	readOnly := runner.executeTool(ctx, chat, "r1", "read", "shell", map[string]any{"command": "git ls-files --stage"})
	if !readOnly.OK || !strings.Contains(readOnly.Content, "tracked.txt") {
		t.Fatalf("read-only discovery failed: %+v", readOnly)
	}
	assertInvariant := func(t *testing.T, wantFile string) {
		t.Helper()
		fileOK, untrackedOK, indexOK := read("tracked.txt") == wantFile, read("untracked.txt") == "untracked\n", read(".git/index") == index
		headOK, stashOK := bytes.Equal(runGit("rev-parse", "HEAD"), head), bytes.Equal(runGit("stash", "list", "--format=%H"), stash)
		if !fileOK || !untrackedOK || !indexOK || !headOK || !stashOK {
			t.Fatalf("worktree invariant: file=%t untracked=%t index=%t HEAD=%t stash=%t", fileOK, untrackedOK, indexOK, headOK, stashOK)
		}
	}
	assertInvariant(t, "dirty\n")

	stream, stopEvents := bus.Subscribe()
	defer stopEvents()
	previousApproval := ""
	for _, check := range []struct{ name, want string }{
		{"cancel", "dirty\n"},
		{"concurrent edit", "concurrent\n"},
		{"run once", "staged\n"},
		{"configured filter", "filter fixture\n"},
	} {
		t.Run(check.name, func(t *testing.T) {
			if check.name == "configured filter" {
				write("tracked.txt", "filter fixture\n")
				write(".gitattributes", "tracked.txt filter=fixture\n")
				runGit("config", "filter.fixture.smudge", "git --version")
			}
			call, cancel := context.WithCancel(ctx)
			defer cancel()
			outcomes := make(chan tools.CallOutcome, 1)
			go func() {
				outcomes <- runner.executeTool(call, chat, "r1", "restore", "shell", map[string]any{"command": "git restore -- tracked.txt"})
			}()
			deadline := time.After(5 * time.Second)
			waiting := true
			approvalID := ""
			for waiting {
				select {
				case event := <-stream:
					if event.Type == events.ApprovalRequired {
						data := event.Data.(map[string]any)
						if data["name"] == "worktree.change" {
							args := data["args"].(map[string]any)
							approvalID, _ = data["call_id"].(string)
							if approvalID == "" || approvalID == previousApproval || !strings.Contains(args["command"].(string), "tracked.txt") {
								t.Fatalf("unexpected approval scope: %v", data)
							}
							waiting = false
						}
					}
				case <-deadline:
					t.Fatal("exact operation approval did not appear")
				}
			}
			if previousApproval != "" && runner.gate.Decide(chat.ID, previousApproval, "once") == nil {
				t.Fatal("an approval was replayed against another call")
			}
			previousApproval = approvalID
			if err := runner.gate.Decide(chat.ID, approvalID, "session"); err == nil {
				t.Fatal("approval accepted a reusable grant")
			}
			switch check.name {
			case "cancel":
				cancel()
			case "concurrent edit":
				write("tracked.txt", "concurrent\n")
				fallthrough
			default:
				if err := runner.gate.Decide(chat.ID, approvalID, "once"); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case outcome := <-outcomes:
				if outcome.OK != (check.name == "run once") {
					t.Fatalf("exact operation result: %+v", outcome)
				}
				if check.name == "configured filter" && !strings.Contains(outcome.Content, "Git filters") {
					t.Fatalf("configured filter was not stopped: %+v", outcome)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("operation did not settle")
			}
			assertInvariant(t, check.want)
		})
	}
}
