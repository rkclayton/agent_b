package tools

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	"harness/internal/config"
	"harness/internal/session"
)

func TestUntrustedContentDoesNotChangeServiceAccountExecution(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is unavailable")
	}
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Shell.ServiceAccount.Enabled = true
	shell := NewShell(cfg.Shell)
	shell.SetCredentialStore(presentShellCredential{})
	shellStarts, scriptStarts := 0, 0
	shell.startService = func(_ string, _ []string, _ string, _ []string, _ config.ShellServiceAccount, _ []byte, _ *lockedBuffer) (runningShellProcess, error) {
		shellStarts++
		return completedShellProcess{}, nil
	}
	shell.startServiceInput = func(_ string, _ []string, _ string, _ []string, _ config.ShellServiceAccount, _ []byte, _ []byte, _ *lockedBuffer) (runningShellProcess, error) {
		scriptStarts++
		return completedShellProcess{}, nil
	}
	chat := &session.Session{ID: "fixture", Workspace: root, Unattended: true}
	chat.MarkExternalContentSeen()
	ctx := WithOperatorConfirmation(t.Context(), func(context.Context, OperatorInvocation) error {
		return errors.New("restricted execution requested operator confirmation")
	})
	if outcome := shell.CallDetailed(ctx, chat, map[string]any{"command": "Write-Output 'fixture'"}); outcome.Err != nil {
		t.Fatal(outcome.Err)
	}
	if outcome := NewRunScript(shell).CallDetailed(ctx, chat, map[string]any{"language": "node", "source": "console.log('fixture')"}); outcome.Err != nil {
		t.Fatal(outcome.Err)
	}
	if shellStarts != 1 || scriptStarts != 1 {
		t.Fatalf("restricted launches: shell=%d script=%d", shellStarts, scriptStarts)
	}
}

func TestReviewedOperatorCallMatchesOneExactInvocation(t *testing.T) {
	chat := &session.Session{ID: "fixture"}
	chat.MarkExternalContentSeen()
	cfg := config.Defaults(t.TempDir()).Shell
	args := map[string]any{"command": "fixture cmd", "timeout_s": 10}
	ctx := WithReviewedOperatorCall(t.Context(), "shell", "first", args)
	if err := confirmOperatorExecution(ctx, cfg, chat, OperatorInvocation{Tool: "shell", Workspace: "other", Args: args}); err == nil {
		t.Fatal("review was accepted for a different workspace")
	}
	if err := confirmOperatorExecution(ctx, cfg, chat, OperatorInvocation{Tool: "shell", Workspace: "first", Args: map[string]any{"command": "fixture cmd", "timeout_s": 11}}); err == nil {
		t.Fatal("review was accepted for different arguments")
	}
	match := OperatorInvocation{Tool: "shell", Workspace: "first", Args: args}
	if err := confirmOperatorExecution(ctx, cfg, chat, match); err != nil {
		t.Fatal(err)
	}
	if err := confirmOperatorExecution(ctx, cfg, chat, match); err == nil {
		t.Fatal("one approval allowed two executions")
	}
}
