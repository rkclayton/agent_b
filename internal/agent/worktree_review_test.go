package agent

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/quietproc"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestOrdinaryShellCommandsRunInAWorktree39n(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is required for the worktree fixture")
	}
	root := t.TempDir()
	if result, err := quietproc.Quiet(exec.Command(git, "-C", root, "init", "-q")).CombinedOutput(); err != nil {
		t.Fatalf("initialize fixture: %v: %s", err, result)
	}
	cfg := config.Defaults(root)
	source := "Write-Output worktree-fixture"
	if runtime.GOOS != "windows" {
		cfg.Shell.Command = []string{"/bin/sh", "-c"}
		source = "printf worktree-fixture"
	}
	shell := tools.NewShell(cfg.Shell)
	registry := tools.New(shell)
	runner := NewRunner(events.NewBus(), registry, nil, nil, func() config.Config { return cfg })
	chat := &session.Session{
		ID: "review-fixture", Workspace: root, Role: "b", Run: session.RunState{RunID: "r1", Status: "running"},
		ToolsEnabled: map[string]bool{"shell": true},
	}
	chat.Append(events.Message{Role: "user", Content: "Review this worktree and check the environment."})
	outcome := runner.executeTool(t.Context(), chat, "r1", "c1", "shell", map[string]any{"command": source, "intent": "inspection"})
	if !outcome.OK || !strings.Contains(outcome.Content, "worktree-fixture") {
		t.Fatalf("ordinary worktree command: %+v", outcome)
	}
}
