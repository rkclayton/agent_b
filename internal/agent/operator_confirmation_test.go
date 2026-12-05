package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestOperatorConfirmationProtectsShellAndScriptAfterUntrustedInput(t *testing.T) {
	for _, name := range []string{"shell", "run_script"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			cfg := config.Defaults(root)
			cfg.Approval.Mode = config.ApprovalModeOff
			cfg.Shell.OperatorContext = true
			command := "Set-Content -LiteralPath 'review-marker.txt' -Value 'approved' -Encoding UTF8"
			if runtime.GOOS != "windows" {
				cfg.Shell.Command = []string{"sh", "-c"}
				command = "printf approved > review-marker.txt"
			}
			args := map[string]any{"command": command}
			if name == "run_script" {
				if _, err := exec.LookPath("node"); err != nil {
					t.Skip("node is unavailable")
				}
				args = map[string]any{"language": "node", "source": "require('fs').writeFileSync('review-marker.txt', 'approved')"}
			}
			bus := events.NewBus()
			eventCh, unsubscribe := bus.Subscribe()
			defer unsubscribe()
			shell := tools.NewShell(cfg.Shell)
			runner := &Runner{bus: bus, tools: tools.New(shell, tools.NewRunScript(shell)), cfg: func() config.Config { return cfg }}
			runner.gate = NewGate(bus, runner.cfg)
			chat := &session.Session{ID: "exposed", Workspace: root, Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{name: true}}
			chat.MarkExternalContentSeen()
			marker := filepath.Join(root, "review-marker.txt")
			checkAbsent := func() {
				t.Helper()
				if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("operation ran before approval: %v", err)
				}
			}
			for _, decision := range []string{"deny", "once", "cancel"} {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				done := make(chan tools.CallOutcome, 1)
				go func() { done <- runner.executeTool(ctx, chat, "run", decision, name, args) }()
				review := waitOperatorCard(t, ctx, eventCh)
				data := review.Data.(map[string]any)
				callID, _ := data["call_id"].(string)
				fields := data["args"].(map[string]any)
				if fields["working_folder"] != root || fields["untrusted_operator_confirmation"] != true || fields["launch_arguments"] == nil {
					t.Fatalf("incomplete review: %+v", fields)
				}
				checkAbsent()
				if err := runner.gate.Decide(chat.ID, callID, "session"); err == nil {
					t.Fatal("the one-time review allowed a chat grant")
				}
				if decision == "cancel" {
					cancel()
				} else if err := runner.gate.Decide(chat.ID, callID, decision); err != nil {
					t.Fatal(err)
				}
				select {
				case outcome := <-done:
					if outcome.OK != (decision == "once") {
						t.Fatalf("decision %s produced %+v", decision, outcome)
					}
				case <-time.After(10 * time.Second):
					t.Fatalf("decision %s did not resolve", decision)
				}
				cancel()
				if decision == "once" {
					content, err := os.ReadFile(marker)
					if err != nil || !strings.Contains(string(content), "approved") {
						t.Fatalf("approved operation did not run: %q %v", content, err)
					}
					if err := os.Remove(marker); err != nil {
						t.Fatal(err)
					}
				} else {
					checkAbsent()
				}
			}
			chat.Unattended = true
			if outcome := runner.executeTool(t.Context(), chat, "run", "unattended", name, args); outcome.OK {
				t.Fatalf("unattended operation ran: %+v", outcome)
			}
			checkAbsent()
			cfg.Shell.AskUntrustedOperator = new(bool)
			shell.Configure(cfg)
			if outcome := runner.executeTool(t.Context(), chat, "run", "disabled", name, args); !outcome.OK {
				t.Fatalf("explicit opt-out did not preserve the ordinary execution route: %+v", outcome)
			}
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			*cfg.Shell.AskUntrustedOperator = true
			shell.Configure(cfg)
			if outcome := runner.executeTool(t.Context(), chat, "run", "enabled", name, args); outcome.OK {
				t.Fatalf("re-enabled review did not protect the unattended operation: %+v", outcome)
			}
			checkAbsent()
			chat.Unattended = false
			cfg.Shell.OperatorContext = false
			cfg.Shell.ServiceAccount.Enabled = true
			shell.Configure(cfg)
			runner.grantIdentityChat(chat.ID, "run")
			standingCtx, cancelStanding := context.WithTimeout(t.Context(), 10*time.Second)
			doneStanding := make(chan tools.CallOutcome, 1)
			go func() { doneStanding <- runner.executeTool(standingCtx, chat, "run", "standing", name, args) }()
			standingCard := waitOperatorCard(t, standingCtx, eventCh)
			standingID := standingCard.Data.(map[string]any)["call_id"].(string)
			if err := runner.gate.Decide(chat.ID, standingID, "deny"); err != nil {
				t.Fatal(err)
			}
			if outcome := <-doneStanding; outcome.OK {
				t.Fatalf("the standing identity grant bypassed review: %+v", outcome)
			}
			cancelStanding()
			checkAbsent()
			cfg.Shell.ServiceAccount.Enabled = false
			shell.Configure(cfg)
			retryCtx, cancelRetry := context.WithTimeout(t.Context(), 10*time.Second)
			doneRetry := make(chan tools.CallOutcome, 1)
			go func() {
				fromBoundary := tools.CallOutcome{OperatorOverrideAvailable: true, OperatorOverrideReason: "fixture boundary"}
				doneRetry <- runner.operatorOverride(retryCtx, chat, "run", "retry", name, "", args, cfg, name == "shell", fromBoundary)
			}()
			retryCard := waitOperatorCard(t, retryCtx, eventCh)
			retryID := retryCard.Data.(map[string]any)["call_id"].(string)
			if retryID != "retry:operator" {
				t.Fatalf("wrong retry card: %s", retryID)
			}
			if err := runner.gate.Decide(chat.ID, retryID, "once"); err != nil {
				t.Fatal(err)
			}
			select {
			case outcome := <-doneRetry:
				if !outcome.OK {
					t.Fatalf("boundary review did not authorize its exact retry: %+v", outcome)
				}
			case <-retryCtx.Done():
				t.Fatal("a second card blocked the approved retry")
			}
			cancelRetry()
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			clean := &session.Session{ID: "clean", Workspace: root, ToolsEnabled: map[string]bool{name: true}}
			if outcome := runner.executeTool(t.Context(), clean, "run", "clean", name, args); !outcome.OK {
				t.Fatalf("an unrelated chat was made subject to the review: %+v", outcome)
			}
		})
	}
}

func waitOperatorCard(t *testing.T, ctx context.Context, notices <-chan events.Event) events.Event {
	t.Helper()
	for {
		select {
		case event := <-notices:
			if event.Type == events.ApprovalRequired {
				return event
			}
		case <-ctx.Done():
			t.Fatal("operator review did not appear")
		}
	}
}
