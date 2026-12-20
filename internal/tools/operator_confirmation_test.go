package tools

import (
	"testing"

	"harness/internal/config"
	"harness/internal/session"
)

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
