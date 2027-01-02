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
			cfg.Approval.Mode = config.ApprovalModeBoundaryOnly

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
			var reports []string
			runner.SetCommandDenied(func(run, tool, command string) { reports = append(reports, run+":"+tool+":"+command) })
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
				for _, wider := range []string{"run", "operator_mode", "folder", "approve_all"} {
					if err := runner.gate.Decide(chat.ID, callID, wider); err == nil {
						t.Fatalf("the review allowed the wider decision %s", wider)
					}
				}
				if decision == "cancel" {
					cancel()
				} else if err := runner.gate.Decide(chat.ID, callID, decision); err != nil {
					t.Fatal(err)
				}
				select {
				case outcome := <-done:
					const no = "The person said no to this command. Do not ask for it again; go on without it or say what you could not do."
					if strings.Contains(outcome.Content, no) != (decision == "deny") {
						t.Fatalf("decision %s misreported %q", decision, outcome.Content)
					}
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
			if len(reports) != 1 || reports[0] != "run:"+name+":"+commandText(args) {
				t.Fatal(reports)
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

// Item 34f: "Don't ask again in this chat" runs the command, ends the
// confirmation for that chat and its helpers, grants nothing wider, and a
// second chat still asks.
func TestOperatorConfirmationChatChoice(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Approval.Mode = config.ApprovalModeBoundaryOnly

	command := "Set-Content -LiteralPath 'chat-marker.txt' -Value 'ran' -Encoding UTF8"
	if runtime.GOOS != "windows" {
		cfg.Shell.Command = []string{"sh", "-c"}
		command = "printf ran > chat-marker.txt"
	}
	args := map[string]any{"command": command, "purpose": "Write the marker\nfile <b>now</b>‮."}
	bus := events.NewBus()
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	shell := tools.NewShell(cfg.Shell)
	runner := &Runner{bus: bus, tools: tools.New(shell, tools.NewRunScript(shell)), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	chat := &session.Session{ID: "first", Workspace: root, Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"shell": true}}
	chat.MarkOutsideContent("a web page from example.test")
	other := &session.Session{ID: "second", Workspace: root, Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"shell": true}}
	other.MarkOutsideContent("the attached file notes.txt")

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := make(chan tools.CallOutcome, 1)
	go func() { done <- runner.executeTool(ctx, chat, "run", "c1", "shell", args) }()
	card := waitOperatorCard(t, ctx, eventCh)
	data := card.Data.(map[string]any)
	fields := data["args"].(map[string]any)
	if fields["outside_source"] != "a web page from example.test" {
		t.Fatalf("card did not name the outside source: %+v", fields)
	}
	if fields["purpose"] != "Write the marker file bnow/b." {
		t.Fatalf("purpose was not made inert: %q", fields["purpose"])
	}
	if arguments := fields["arguments"].(map[string]any); arguments["purpose"] != nil {
		t.Fatalf("purpose repeated in the command arguments: %+v", arguments)
	}
	if err := runner.gate.Decide(chat.ID, data["call_id"].(string), "session"); err != nil {
		t.Fatal(err)
	}
	if outcome := <-done; !outcome.OK {
		t.Fatalf("chat choice did not run the command: %+v", outcome)
	}
	if !chat.UntrustedConfirmOff() {
		t.Fatal("chat choice was not recorded on the chat")
	}
	if runner.hasPolicyChatGrant(chat.ID, outsideFolderChatGrant) {
		t.Fatal("chat choice granted more than this confirmation")
	}
	decided := false
	for !decided {
		select {
		case event := <-eventCh:
			if event.Type == events.ApprovalDecided {
				payload := event.Data.(map[string]any)
				if payload["decision"] != "session" || payload["untrusted_operator"] != true {
					t.Fatalf("decision event does not carry the chat choice: %+v", payload)
				}
				decided = true
			}
		case <-ctx.Done():
			t.Fatal("no decision event")
		}
	}

	// the same chat no longer asks, nor does its helper.
	if outcome := runner.executeTool(ctx, chat, "run", "c2", "shell", args); !outcome.OK {
		t.Fatalf("the chat asked again: %+v", outcome)
	}
	helper := &session.Session{ID: "first-helper", ParentSessionID: chat.ID, Workspace: root, Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"shell": true}}
	helper.MarkExternalContentSeen()
	helperCtx := context.WithValue(ctx, operatorReviewOwnerKey{}, operatorReviewOwner{chat: chat, runID: "run"})
	if outcome := runner.executeTool(helperCtx, helper, "helper-run", "h1", "shell", args); !outcome.OK {
		t.Fatalf("the chat's helper asked again: %+v", outcome)
	}

	// another chat still asks.
	otherDone := make(chan tools.CallOutcome, 1)
	go func() { otherDone <- runner.executeTool(ctx, other, "run", "o1", "shell", args) }()
	otherCard := waitOperatorCard(t, ctx, eventCh)
	otherFields := otherCard.Data.(map[string]any)["args"].(map[string]any)
	if otherFields["outside_source"] != "the attached file notes.txt" {
		t.Fatalf("second chat card: %+v", otherFields)
	}
	if err := runner.gate.Decide(other.ID, otherCard.Data.(map[string]any)["call_id"].(string), "deny"); err != nil {
		t.Fatal(err)
	}
	if outcome := <-otherDone; outcome.OK {
		t.Fatalf("second chat ran without its own answer: %+v", outcome)
	}
}

func TestCommandPurposeBounds(t *testing.T) {
	long := strings.Repeat("a", 400)
	if got := commandPurpose(map[string]any{"purpose": long}); len([]rune(got)) != MaxCommandPurpose || !strings.HasSuffix(got, "…") {
		t.Fatalf("long purpose not cut at %d: %d", MaxCommandPurpose, len([]rune(got)))
	}
	if got := commandPurpose(map[string]any{}); got != "" {
		t.Fatalf("absent purpose: %q", got)
	}
	if got := commandPurpose(map[string]any{"purpose": "a\x00b‏c\r\n\td"}); got != "abc d" {
		t.Fatalf("control and direction characters: %q", got)
	}
}

func TestPersonDeniesChangedAndNextMessageCommands(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeAll
	bus := events.NewBus()
	stream, off := bus.Subscribe()
	defer off()
	runner := &Runner{bus: bus, tools: tools.New(tools.NewShell(cfg.Shell)), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	chat := &session.Session{ID: "chat", Workspace: t.TempDir(), ToolsEnabled: map[string]bool{"shell": true}}
	for i, command := range []string{"echo one", "echo two", "echo one"} {
		run := "first"
		if i == 2 {
			chat.AppendUser(events.Message{ID: "later", Role: "user", Content: "Check again"})
			run = "next"
		}
		id := string(rune('a' + i))
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		done := make(chan tools.CallOutcome, 1)
		go func() { done <- runner.executeTool(ctx, chat, run, id, "shell", map[string]any{"command": command}) }()
		card := waitOperatorCard(t, ctx, stream)
		if card.Data.(map[string]any)["call_id"] != id {
			cancel()
			t.Fatal(card)
		}
		if err := runner.gate.Decide(chat.ID, id, "deny"); err != nil {
			cancel()
			t.Fatal(err)
		}
		got := <-done
		cancel()
		if got.OK || got.Content != commandDeniedByPerson {
			t.Fatal(got)
		}
	}
}
