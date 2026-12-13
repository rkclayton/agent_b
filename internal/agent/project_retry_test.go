package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestStableCommandFailuresReuseRecoveryAndBoundBlindRetries(t *testing.T) {
	chat := &session.Session{ID: "fixture", Workspace: t.TempDir()}
	previous := runRecovery{Version: 1}
	code := int64(7)
	outcome := tools.CommandOutcome{
		Run: "before", State: "exited", Purpose: "verification", Operation: "first-wrapper",
		RetryKey: "picker-target-inputs-and-actor", RetryTarget: "picker.ps1", Diagnostic: "picker-proof", Exit: &code,
	}
	previous.recordCommandFailure(recoveryCommand{CommandOutcome: outcome, Evidence: "previous-proof"})
	if err := previous.save(chat); err != nil {
		t.Fatal(err)
	}
	resumed := openRecovery(chat)
	if !resumed.needsRecovery() {
		t.Fatal("the unresolved proof was lost on reopen")
	}

	outcome.Run = "after"
	guard := newRunGuards(5)
	for index := 1; index <= 4; index++ {
		outcome.Operation = fmt.Sprintf("wrapper-%d", index)
		outcome.ElapsedMS = int64(index * 3000)
		call := fmt.Sprintf("call-%d", index)
		resumed.recordCommandFailure(recoveryCommand{CommandOutcome: outcome, Evidence: call})
		reason, detail, prior := guard.ObserveCommand(call, outcome, resumed.priorCommandEvidence(outcome, "after"))
		switch index {
		case 1:
			if reason != "steer" || !strings.Contains(detail, "previous-proof") || !strings.Contains(detail, "picker.ps1 recorded nonzero_exit") {
				t.Fatalf("reopened hint = %q %q", reason, detail)
			}
		case 4:
			if reason != "cycle" || prior != "call-1" {
				t.Fatalf("unchanged fourth call = %q %q", reason, prior)
			}
		default:
			if reason != "" {
				t.Fatalf("repeated hint or early limit on %d: %q", index, reason)
			}
		}
	}
	if len(resumed.Failures) != 1 || resumed.Failures[0].Count != 5 {
		t.Fatalf("recovery failed to merge wrappers: %+v", resumed.Failures)
	}
	guard.ResetCycle()
	if reason, _, _ := guard.ObserveCommand("explicit-rerun", outcome, ""); reason != "" {
		t.Fatalf("explicit continuation counted the earlier streak: %s", reason)
	}
	outcome.RetryKey = "picker-changed-input"
	if reason, _, _ := guard.ObserveCommand("changed", outcome, ""); reason != "" {
		t.Fatalf("changed input was suppressed: %s", reason)
	}
	outcome.State = "launch_failed"
	resumed.recordCommandFailure(recoveryCommand{CommandOutcome: outcome, Evidence: "launch-evidence"})
	if len(resumed.Failures) != 2 || resumed.Failures[1].Cause != "launch_failed" {
		t.Fatal("different failure steps were merged")
	}
}

func TestRepeatedShellProofReportsEvidenceBeforeStopping(t *testing.T) {
	for _, name := range []string{"nonzero_exit", "timed_out"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			target, source := "verify-picker.sh", "#!/bin/sh\nprintf 'picker proof failed\\n' >&2\nexit 7\n"
			commands := []string{"./" + target, "'./" + target + "'", "\"./" + target + "\"", "./" + target}
			if runtime.GOOS == "windows" {
				target, source = "verify-picker.ps1", "[Console]::Error.WriteLine('picker proof failed')\nexit 7\n"
				commands = []string{"& './" + target + "'", "& \"./" + target + "\"", "& ./" + target, "./" + target}
				if name == "timed_out" {
					source = "Start-Sleep -Seconds 8\n"
				}
			} else if name == "timed_out" {
				source = "#!/bin/sh\nsleep 8\n"
			}
			if err := os.WriteFile(filepath.Join(root, target), []byte(source), 0o700); err != nil {
				t.Fatal(err)
			}

			var requests atomic.Int32
			var sawHint atomic.Bool
			timeout := 8
			if name == "timed_out" {
				timeout = 1
			}
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				turn := int(requests.Add(1))
				if body, err := io.ReadAll(req.Body); err == nil && turn == 3 && strings.Contains(string(body), "Previous evidence m-") {
					sawHint.Store(true)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				args, _ := json.Marshal(map[string]any{"command": commands[(turn-1)%len(commands)], "intent": "verification", "timeout_s": timeout})
				delta := map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("proof-%d", turn),
					"type": "function", "function": map[string]any{"name": "shell", "arguments": string(args)}}}}
				block, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": "tool_calls"}},
					"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 1}})
				fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", block)
			}))
			defer model.Close()

			cfg := config.Defaults(root)
			if runtime.GOOS != "windows" {
				cfg.Shell.Command = []string{"sh", "-c"}
			}
			cfg.Shell.ServiceAccount.Enabled = false
			cfg.Context.Accounting = "estimated"
			conn := cfg.Connections[0]
			conn.ID, conn.BaseURL = "main", model.URL
			conn.Context.NCtx, conn.Context.ReserveOutput = 32768, 8192
			conn.Capabilities.Streaming, conn.Capabilities.ToolCalls = true, true
			conn.Capabilities.OverflowBehavior = "error"
			bus := events.NewBus()
			shell := tools.NewShell(cfg.Shell)
			runner := NewRunner(bus, tools.New(shell), &PromptRenderer{text: "system"}, func(id string) (*config.Connection, bool) { return &conn, id == conn.ID }, func() config.Config { return cfg })
			chat := &session.Session{ID: "retry-proof", ConnectionID: conn.ID, Workspace: root, Runnable: true,
				Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"shell": true}, ToolCalls: map[string]int{},
				SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			if _, err := runner.AddUser(ctx, chat, "Run the folder-picker proof in this disposable fixture."); err != nil {
				t.Fatal(err)
			}
			reason, detail, _ := runner.Run(ctx, chat, "run-picker")
			if reason != "cycle" || !strings.Contains(detail, name) || requests.Load() != 4 || !sawHint.Load() {
				t.Fatalf("stop=%q detail=%q calls=%d earlier evidence shown=%v", reason, detail, requests.Load(), sawHint.Load())
			}
		})
	}
}

func TestTypedTimeoutLimitAllowsPollingAndExpectedNegativeChecks(t *testing.T) {
	guard := newRunGuards(5)
	outcome := tools.CommandOutcome{State: "running", Purpose: "verification", RetryKey: "fixture-picker"}
	for index := 0; index < 10; index++ {
		outcome.WaitTimedOut, outcome.Next = true, int64(index*4)
		if reason, _, _ := guard.ObserveCommand("poll", outcome, ""); reason != "" {
			t.Fatalf("progress poll %d produced %q", index, reason)
		}
	}
	outcome.State, outcome.Purpose = "timed_out", "inspection"
	for index := 0; index < 10; index++ {
		if reason, _, _ := guard.ObserveCommand("negative-check", outcome, ""); reason != "" {
			t.Fatalf("expected negative inspection produced %q", reason)
		}
	}
	outcome.Purpose = "verification"
	for index := 1; index <= 4; index++ {
		outcome.ID = fmt.Sprintf("process-%d", index)
		outcome.ElapsedMS = int64(index * 1000)
		reason, detail, _ := guard.ObserveCommand(outcome.ID, outcome, "")
		if (index == 4) != (reason == "cycle") {
			t.Fatalf("child timeout %d = %q (%q)", index, reason, detail)
		}
		if repeated, _, _ := guard.ObserveCommand("wait-again", outcome, ""); repeated != "" {
			t.Fatalf("duplicate terminal receipt = %q", repeated)
		}
	}
	outcome.ID, outcome.RetryKey, outcome.State = "", "fixture-picker", "cancelled"
	for index := 0; index < 8; index++ {
		if reason, _, _ := guard.ObserveCommand("cancelled", outcome, ""); reason != "" {
			t.Fatalf("a cancellation led to %q", reason)
		}
	}
}

func BenchmarkFullCommandRepeatWindow(b *testing.B) {
	guard := newRunGuards(5)
	exit := int64(7)
	outcomes := make([]tools.CommandOutcome, 64)
	for index := range outcomes {
		outcomes[index] = tools.CommandOutcome{State: "exited", Purpose: "verification", RetryKey: fmt.Sprint(index), Exit: &exit}
		guard.ObserveCommand("setup", outcomes[index], "")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		guard.ObserveCommand("fixture", outcomes[index%len(outcomes)], "")
	}
}
