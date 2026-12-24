package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

type shellPolicyTool struct {
	normalCalls   int
	overrideCalls int
	offerOverride bool
	operatorArgs  map[string]any
	normalArgs    map[string]any
}

type runScriptPolicyTool struct{ calls int }

func (*runScriptPolicyTool) Name() string           { return "run_script" }
func (*runScriptPolicyTool) Description() string    { return "test script" }
func (*runScriptPolicyTool) Schema() map[string]any { return map[string]any{} }
func (t *runScriptPolicyTool) Call(context.Context, *session.Session, map[string]any) (string, error) {
	t.calls++
	return "script-ok", nil
}

func (*shellPolicyTool) Name() string           { return "shell" }
func (*shellPolicyTool) Description() string    { return "test shell" }
func (*shellPolicyTool) Schema() map[string]any { return map[string]any{} }
func (t *shellPolicyTool) Call(context.Context, *session.Session, map[string]any) (string, error) {
	return "unused", nil
}
func (t *shellPolicyTool) CallDetailed(_ context.Context, _ *session.Session, args map[string]any) tools.CallDetail {
	t.normalCalls++
	t.normalArgs = args
	if t.offerOverride {
		return tools.CallDetail{Content: "exit=1\nAccess is denied.", OperatorOverrideReason: "service account was denied permission"}
	}
	return tools.CallDetail{Content: "exit=0\nservice-ok"}
}
func (t *shellPolicyTool) CallAsOperator(_ context.Context, _ *session.Session, args map[string]any) (string, error) {
	t.overrideCalls++
	t.operatorArgs = args
	return "exit=0\noperator-ok", nil
}
func shellPolicyRunner(t *testing.T, cfg config.Config, tool *shellPolicyTool) (*Runner, *session.Session, *events.Bus) {
	t.Helper()
	bus := events.NewBus()
	runner := &Runner{bus: bus, tools: tools.New(tool), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{
		ID:           "session",
		Workspace:    t.TempDir(),
		Run:          session.RunState{Status: "running"},
		ToolsEnabled: map[string]bool{"shell": true},
	}
	return runner, s, bus
}

func nextApprovalEvent(t *testing.T, eventCh <-chan events.Event) events.Event {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case event := <-eventCh:
			if event.Type == events.ApprovalRequired {
				return event
			}
		case <-deadline:
			t.Fatal("timed out waiting for approval")
		}
	}
}

func TestShellApprovalMatrix(t *testing.T) {
	modes := []string{
		config.ApprovalModeBoundaryOnly,
		config.ApprovalModeBoundaryOnly,
		config.ApprovalModeMutating,
		config.ApprovalModeAll,
	}
	for _, serviceEnabled := range []bool{false} {
		for _, mode := range modes {
			name := "service-off/" + mode
			if serviceEnabled {
				name = "service-on/" + mode
			}
			t.Run(name, func(t *testing.T) {
				cfg := config.Defaults(t.TempDir())
				cfg.Approval.Mode = mode

				tool := &shellPolicyTool{}
				runner, s, bus := shellPolicyRunner(t, cfg, tool)
				eventCh, unsubscribe := bus.Subscribe()
				defer unsubscribe()
				done := make(chan tools.CallOutcome, 1)
				args := map[string]any{"command": "Write-Output service-ok"}
				go func() { done <- runner.executeTool(context.Background(), s, "run", "call", "shell", args) }()

				wantPrompt := mode == config.ApprovalModeMutating || mode == config.ApprovalModeAll
				if !wantPrompt {
					select {
					case event := <-eventCh:
						t.Fatalf("unexpected approval event: %#v", event)
					case outcome := <-done:
						if !outcome.OK || outcome.UserContext || tool.normalCalls != 1 || tool.overrideCalls != 0 {
							t.Fatalf("silent outcome=%+v normal=%d operator=%d", outcome, tool.normalCalls, tool.overrideCalls)
						}
					case <-time.After(2 * time.Second):
						t.Fatal("silent shell call did not complete")
					}
					return
				}

				event := nextApprovalEvent(t, eventCh)
				data, ok := event.Data.(map[string]any)
				if !ok || data["boundary_escape"] != false || data["call_id"] != "call" || data["name"] != "shell" {
					t.Fatalf("shell policy event=%#v", event)
				}
				eventArgs, ok := data["args"].(map[string]any)
				if !ok || eventArgs["command"] != args["command"] {
					t.Fatalf("shell policy args=%#v", data["args"])
				}
				if tool.normalCalls != 0 || tool.overrideCalls != 0 {
					t.Fatalf("shell executed before approval: normal=%d operator=%d", tool.normalCalls, tool.overrideCalls)
				}
				if err := runner.gate.Decide(s.ID, "call", "once"); err != nil {
					t.Fatal(err)
				}
				select {
				case outcome := <-done:
					if !outcome.OK || outcome.UserContext || tool.normalCalls != 1 || tool.overrideCalls != 0 {
						t.Fatalf("approved outcome=%+v normal=%d operator=%d", outcome, tool.normalCalls, tool.overrideCalls)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("approved shell call did not complete")
				}
			})
		}
	}
}

func TestRunScriptSessionGrantCoversLanguageAndSourceOnlyWithinChat(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeMutating

	bus := events.NewBus()
	tool := &runScriptPolicyTool{}
	runner := &Runner{bus: bus, tools: tools.New(tool), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "session", Workspace: t.TempDir(), Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"run_script": true}}
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	first := make(chan tools.CallOutcome, 1)
	go func() {
		first <- runner.executeTool(context.Background(), s, "run-1", "call-1", "run_script", map[string]any{"language": "powershell", "source": "Write-Output first"})
	}()
	nextApprovalEvent(t, eventCh)
	if err := runner.gate.Decide(s.ID, "call-1", "session"); err != nil {
		t.Fatal(err)
	}
	if outcome := <-first; !outcome.OK || tool.calls != 1 {
		t.Fatalf("first=%+v calls=%d", outcome, tool.calls)
	}
	for len(eventCh) > 0 {
		<-eventCh
	}
	second := runner.executeTool(context.Background(), s, "run-2", "call-2", "run_script", map[string]any{"language": "node", "source": "console.log('different')"})
	if !second.OK || tool.calls != 2 {
		t.Fatalf("second=%+v calls=%d", second, tool.calls)
	}
	assertNoAdditionalApprovalRequired(t, eventCh)

	other := &session.Session{ID: "other", Workspace: t.TempDir(), Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"run_script": true}}
	third := make(chan tools.CallOutcome, 1)
	go func() {
		third <- runner.executeTool(context.Background(), other, "run-3", "call-3", "run_script", map[string]any{"language": "node", "source": "console.log('new chat')"})
	}()
	required := nextApprovalEvent(t, eventCh)
	if required.SessionID != other.ID {
		t.Fatalf("new-chat approval session=%q", required.SessionID)
	}
	if err := runner.gate.Decide(other.ID, "call-3", "deny"); err != nil {
		t.Fatal(err)
	}
	if outcome := <-third; outcome.OK || tool.calls != 2 {
		t.Fatalf("denied new-chat outcome=%+v calls=%d", outcome, tool.calls)
	}
}

func TestRunScriptOnceStillPromptsNextCallAndDenyStillRefuses(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeMutating

	bus := events.NewBus()
	tool := &runScriptPolicyTool{}
	runner := &Runner{bus: bus, tools: tools.New(tool), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "session", Workspace: t.TempDir(), Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"run_script": true}}
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	first := make(chan tools.CallOutcome, 1)
	go func() {
		first <- runner.executeTool(context.Background(), s, "run", "call-1", "run_script", map[string]any{"language": "powershell", "source": "first"})
	}()
	nextApprovalEvent(t, eventCh)
	if err := runner.gate.Decide(s.ID, "call-1", "once"); err != nil {
		t.Fatal(err)
	}
	if outcome := <-first; !outcome.OK || tool.calls != 1 {
		t.Fatalf("once outcome=%+v calls=%d", outcome, tool.calls)
	}
	second := make(chan tools.CallOutcome, 1)
	go func() {
		second <- runner.executeTool(context.Background(), s, "run", "call-2", "run_script", map[string]any{"language": "node", "source": "second"})
	}()
	nextApprovalEvent(t, eventCh)
	if err := runner.gate.Decide(s.ID, "call-2", "deny"); err != nil {
		t.Fatal(err)
	}
	if outcome := <-second; outcome.OK || tool.calls != 1 {
		t.Fatalf("deny outcome=%+v calls=%d", outcome, tool.calls)
	}
}

func TestShellSessionGrantCrossesRunsAndLapsesOnClose(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeMutating

	tool := &shellPolicyTool{}
	runner, s, bus := shellPolicyRunner(t, cfg, tool)
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	done := make(chan tools.CallOutcome, 1)
	go func() {
		done <- runner.executeTool(context.Background(), s, "run-1", "call-1", "shell", map[string]any{"command": "Write-Output first"})
	}()
	nextApprovalEvent(t, eventCh)
	if err := runner.gate.Decide(s.ID, "call-1", "session"); err != nil {
		t.Fatal(err)
	}
	if outcome := <-done; !outcome.OK || outcome.UserContext {
		t.Fatalf("first=%+v", outcome)
	}
	second := runner.executeTool(context.Background(), s, "run-2", "call-2", "shell", map[string]any{"command": "Write-Output second"})
	if !second.OK || second.UserContext || tool.normalCalls != 2 {
		t.Fatalf("second=%+v calls=%d", second, tool.normalCalls)
	}
	foundGrant := false
	for len(eventCh) > 0 {
		event := <-eventCh
		data, _ := event.Data.(map[string]any)
		if event.Type == events.ShellGrant {
			foundGrant = data["run_id"] == "run-1" && data["scope"] == "session" && data["rule"] == shellGrantPolicy && data["identity"] == "operator"
		}
	}
	if !foundGrant {
		t.Fatal("missing durable session shell.grant shape")
	}
	runner.LapseSessionGrants(s.ID)
	lapsed := <-eventCh
	lapseData, _ := lapsed.Data.(map[string]any)
	if lapsed.Type != events.ShellGrantLapsed || lapseData["run_id"] != "run-1" || lapseData["scope"] != "session" || lapseData["rule"] != shellGrantPolicy || lapseData["identity"] != "operator" || lapseData["reason"] != "session closed" {
		t.Fatalf("shell lapse=%#v", lapsed)
	}
	done = make(chan tools.CallOutcome, 1)
	go func() {
		done <- runner.executeTool(context.Background(), s, "run-3", "call-3", "shell", map[string]any{"command": "Write-Output third"})
	}()
	nextApprovalEvent(t, eventCh)
	if err := runner.gate.Decide(s.ID, "call-3", "deny"); err != nil {
		t.Fatal(err)
	}
	<-done
}

func TestDeniedShellPolicyExecutesNothing(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeMutating

	tool := &shellPolicyTool{}
	runner, s, bus := shellPolicyRunner(t, cfg, tool)
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	done := make(chan tools.CallOutcome, 1)
	go func() {
		done <- runner.executeTool(context.Background(), s, "run", "call", "shell", map[string]any{"command": "Write-Output must-not-run"})
	}()
	event := nextApprovalEvent(t, eventCh)
	data := event.Data.(map[string]any)
	if data["boundary_escape"] != false {
		t.Fatalf("shell policy was classified as boundary escape: %#v", data)
	}
	if err := runner.gate.Decide(s.ID, "call", "deny"); err != nil {
		t.Fatal(err)
	}
	select {
	case outcome := <-done:
		if outcome.OK || !strings.Contains(outcome.Content, "denied by user") || outcome.UserContext {
			t.Fatalf("denied outcome=%+v", outcome)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("denied shell policy did not complete")
	}
	if tool.normalCalls != 0 || tool.overrideCalls != 0 {
		t.Fatalf("denied shell executed: normal=%d operator=%d", tool.normalCalls, tool.overrideCalls)
	}
}

func TestShellPolicyChatGrantCoversLaterCallsAndLapsesOnClose(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeMutating

	tool := &shellPolicyTool{}
	runner, s, bus := shellPolicyRunner(t, cfg, tool)
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()

	done := make(chan tools.CallOutcome, 1)
	go func() {
		done <- runner.executeTool(context.Background(), s, "run-1", "call-1", "shell", map[string]any{"command": "Write-Output first"})
	}()
	nextApprovalEvent(t, eventCh)
	if err := runner.gate.Decide(s.ID, "call-1", "run"); err == nil {
		t.Fatal("the shell card accepted run, which no button on it sends")
	}
	if err := runner.gate.Decide(s.ID, "call-1", "session"); err != nil {
		t.Fatal(err)
	}
	if outcome := <-done; !outcome.OK || outcome.UserContext {
		t.Fatalf("first outcome=%+v", outcome)
	}
	second := runner.executeTool(context.Background(), s, "run-1", "call-2", "shell", map[string]any{"command": "Write-Output second"})
	if !second.OK || second.UserContext || tool.normalCalls != 2 {
		t.Fatalf("second outcome=%+v calls=%d", second, tool.normalCalls)
	}
	runner.LapseSessionGrants(s.ID)
	types := []string{}
	for len(eventCh) > 0 {
		types = append(types, (<-eventCh).Type)
	}
	if !strings.Contains(strings.Join(types, ","), events.ShellGrant) || !strings.Contains(strings.Join(types, ","), events.ShellGrantLapsed) {
		t.Fatalf("events=%v", types)
	}

	done = make(chan tools.CallOutcome, 1)
	go func() {
		done <- runner.executeTool(context.Background(), s, "run-2", "call-3", "shell", map[string]any{"command": "Write-Output third"})
	}()
	nextApprovalEvent(t, eventCh)
	if tool.normalCalls != 2 {
		t.Fatal("lapsed run executed before a new decision")
	}
	if err := runner.gate.Decide(s.ID, "call-3", "deny"); err != nil {
		t.Fatal(err)
	}
	<-done
}
