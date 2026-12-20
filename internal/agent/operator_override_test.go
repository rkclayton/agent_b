package agent

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

type countedIdentityTool struct {
	tool          tools.Tool
	normalCalls   int
	overrideCalls int
}

func (t *countedIdentityTool) Name() string           { return t.tool.Name() }
func (t *countedIdentityTool) Description() string    { return t.tool.Description() }
func (t *countedIdentityTool) Schema() map[string]any { return t.tool.Schema() }
func (t *countedIdentityTool) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	return t.tool.Call(ctx, s, args)
}
func (t *countedIdentityTool) CallDetailed(ctx context.Context, s *session.Session, args map[string]any) tools.CallDetail {
	t.normalCalls++
	return t.tool.(tools.DetailedTool).CallDetailed(ctx, s, args)
}
func (t *countedIdentityTool) CallAsOperator(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	t.overrideCalls++
	return t.tool.(tools.OperatorOverrideTool).CallAsOperator(ctx, s, args)
}

type overrideTestTool struct {
	name          string
	normalCalls   int
	overrideCalls int
	lastArgs      map[string]any
}

func (t *overrideTestTool) Name() string {
	if t.name == "" {
		return "shell"
	}
	return t.name
}
func (*overrideTestTool) Description() string    { return "test" }
func (*overrideTestTool) Schema() map[string]any { return map[string]any{} }
func (*overrideTestTool) Call(context.Context, *session.Session, map[string]any) (string, error) {
	return "unused", nil
}
func (t *overrideTestTool) CallDetailed(_ context.Context, _ *session.Session, args map[string]any) tools.CallDetail {
	t.normalCalls++
	t.lastArgs = args
	return tools.CallDetail{Content: "exit=1\nAccess to the path is denied.", OperatorOverrideReason: "service account was denied permission"}
}
func (t *overrideTestTool) CallAsOperator(_ context.Context, _ *session.Session, args map[string]any) (string, error) {
	t.overrideCalls++
	t.lastArgs = args
	return "exit=0\noperator-ok", nil
}

func TestOperatorOverrideRequiresApprovalEvenWhenApprovalModeOff(t *testing.T) {
	testOperatorOverrideRequiresApproval(t, config.ApprovalModeOff)
}

func TestOperatorOverrideRequiresApprovalInBoundaryOnlyMode(t *testing.T) {
	testOperatorOverrideRequiresApproval(t, config.ApprovalModeBoundaryOnly)
}

func testOperatorOverrideRequiresApproval(t *testing.T, approvalMode string) {
	t.Helper()
	bus := events.NewBus()
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = approvalMode
	tool := &overrideTestTool{}
	runner := &Runner{bus: bus, tools: tools.New(tool), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "session", Workspace: t.TempDir(), Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"shell": true}}
	type result struct {
		content         string
		ok              bool
		operatorContext bool
	}
	done := make(chan result, 1)
	go func() {
		outcome := runner.executeTool(context.Background(), s, "run", "call", "shell", map[string]any{"command": "Set-Content protected.txt value"})
		done <- result{content: outcome.Content, ok: outcome.OK, operatorContext: outcome.UserContext}
	}()

	var required events.Event
	select {
	case required = <-eventCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for operator approval")
	}
	if required.Type != events.ApprovalRequired {
		t.Fatalf("event type=%q, want %q", required.Type, events.ApprovalRequired)
	}
	data, ok := required.Data.(map[string]any)
	if !ok || data["call_id"] != "call:operator" || data["name"] != "shell.operator_override" || data["boundary_escape"] != true {
		t.Fatalf("approval data=%#v", required.Data)
	}
	args, ok := data["args"].(map[string]any)
	if !ok || args["command"] != "Set-Content protected.txt value" || args["scope"] != "rerun this exact command once" {
		t.Fatalf("approval args=%#v", data["args"])
	}
	if status := s.Snapshot().Run.Status; status != "paused" {
		t.Fatalf("run status=%q, want paused", status)
	}
	if err := runner.gate.Decide(s.ID, "call:operator", "once"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if !got.ok || !got.operatorContext || got.content != "exit=0\noperator-ok" {
			t.Fatalf("result=%#v", got)
		}
		if strings.Contains(got.content, "Access to the path is denied") {
			t.Fatalf("successful override retained the superseded denial: %q", got.content)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approved retry")
	}
	if tool.normalCalls != 1 || tool.overrideCalls != 1 {
		t.Fatalf("normal calls=%d override calls=%d", tool.normalCalls, tool.overrideCalls)
	}
}

func TestOperatorOverrideDenialDoesNotRetry(t *testing.T) {
	bus := events.NewBus()
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeOff
	tool := &overrideTestTool{}
	runner := &Runner{bus: bus, tools: tools.New(tool), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "session", Workspace: t.TempDir(), Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"shell": true}}
	type denialResult struct {
		content string
		note    string
		ok      bool
	}
	done := make(chan denialResult, 1)
	go func() {
		outcome := runner.executeTool(context.Background(), s, "run", "call", "shell", map[string]any{"command": "Set-Content protected.txt value"})
		content, ok := outcome.Content, outcome.OK
		note, _ := outcome.Metadata["harness_note"].(string)
		done <- denialResult{content: content, note: note, ok: ok}
	}()
	select {
	case <-eventCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for operator approval")
	}
	if err := runner.gate.Decide(s.ID, "call:operator", "deny"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		// Item 2eo: the denial is a harness note, not part of what the tool returned.
		denialReported := strings.Contains(got.note, "denied by the user") && strings.Contains(got.content, "[harness: outside-folder access was offered and denied by the user]")
		if got.ok || !denialReported || !strings.Contains(got.content, "Access to the path is denied") {
			t.Fatalf("denial result=%#v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for denied retry")
	}
	if tool.overrideCalls != 0 {
		t.Fatalf("denied override ran %d times", tool.overrideCalls)
	}
}

func TestFileToolOperatorOverrideUsesPathAndExactCall(t *testing.T) {
	bus := events.NewBus()
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeOff
	tool := &overrideTestTool{name: "read_file"}
	runner := &Runner{bus: bus, tools: tools.New(tool), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "session", Workspace: t.TempDir(), Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"read_file": true}}
	type fileResult struct {
		content string
		note    string
		ok      bool
	}
	done := make(chan fileResult, 1)
	go func() {
		outcome := runner.executeTool(context.Background(), s, "run", "call", "read_file", map[string]any{"path": `C:\allowed.txt`})
		content, ok := outcome.Content, outcome.OK
		note, _ := outcome.Metadata["harness_note"].(string)
		done <- fileResult{content: content, note: note, ok: ok}
	}()
	required := <-eventCh
	data := required.Data.(map[string]any)
	args := data["args"].(map[string]any)
	if data["name"] != "read_file.operator_override" || args["path"] != `C:\allowed.txt` || args["scope"] != "rerun this exact tool call once" {
		t.Fatalf("approval data=%#v", data)
	}
	if err := runner.gate.Decide(s.ID, "call:operator", "once"); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if !got.ok || !strings.Contains(got.note, "outside-folder access succeeded; exact tool call rerun once") || strings.Contains(got.content, "outside-folder access succeeded") || tool.overrideCalls != 1 {
		t.Fatalf("result=%#v override calls=%d", got, tool.overrideCalls)
	}
}

// Item 34w (audit row 8): no button on a Run-as-you file card sends "run", so the
// gate refuses it; "Just once" covers only its own call and the next call asks.
type emptyOverrideTool struct{ overrideTestTool }

func (t *emptyOverrideTool) CallAsOperator(context.Context, *session.Session, map[string]any) (string, error) {
	t.overrideCalls++
	return "", nil
}

type failedOverrideTestTool struct {
	overrideTestTool
	err error
}

func (t *failedOverrideTestTool) CallAsOperator(context.Context, *session.Session, map[string]any) (string, error) {
	t.overrideCalls++
	return "", t.err
}

func TestFailedApprovedOutsideAccessIsLabeled(t *testing.T) {
	for _, tc := range []struct {
		name, tool string
		err        error
		wantNote   bool
	}{{"identity failure", "find_files", os.ErrPermission, true}, {"script exited nonzero", "run_script", fmt.Errorf("command failed\nexit=7\nfixture stderr"), false}} {
		t.Run(tc.name, func(t *testing.T) {
			bus := events.NewBus()
			eventCh, unsubscribe := bus.Subscribe()
			defer unsubscribe()
			cfg := config.Defaults(t.TempDir())

			tool := &failedOverrideTestTool{overrideTestTool: overrideTestTool{name: tc.tool}, err: tc.err}
			runner := &Runner{bus: bus, tools: tools.New(tool), cfg: func() config.Config { return cfg }}
			runner.gate = NewGate(bus, runner.cfg)
			s := &session.Session{ID: "session", Workspace: t.TempDir(), Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{tc.tool: true}}
			done := make(chan tools.CallOutcome, 1)
			go func() {
				done <- runner.executeTool(context.Background(), s, "run", "call", tc.tool, map[string]any{"path": `C:\`, "source": "exit 7"})
			}()
			<-eventCh
			if err := runner.gate.Decide(s.ID, "call:operator", "once"); err != nil {
				t.Fatal(err)
			}
			outcome := <-done
			hasNote := strings.Contains(outcome.Content, "override was attempted but failed") || outcome.Metadata["harness_note"] != nil
			if outcome.OK || !outcome.UserContext || tool.overrideCalls != 1 || hasNote != tc.wantNote {
				t.Fatalf("outcome=%+v", outcome)
			}
		})
	}
}

func TestSuccessfulEmptyOperatorOverrideIsUnambiguous(t *testing.T) {
	bus := events.NewBus()
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	cfg := config.Defaults(t.TempDir())
	tool := &emptyOverrideTool{overrideTestTool{name: "list_dir"}}
	runner := &Runner{bus: bus, tools: tools.New(tool), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "session", Workspace: t.TempDir(), Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"list_dir": true}}
	done := make(chan string, 1)
	go func() {
		outcome := runner.executeTool(context.Background(), s, "run", "call", "list_dir", map[string]any{})
		note, _ := outcome.Metadata["harness_note"].(string)
		done <- note + "\n" + outcome.Content
	}()
	<-eventCh
	if err := runner.gate.Decide(s.ID, "call:operator", "once"); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if !strings.Contains(got, "outside-folder access succeeded") || !strings.Contains(got, "completed with no output") || strings.Contains(got, "Access to the path is denied") {
		t.Fatalf("ambiguous empty override result: %q", got)
	}
}

func assertNoAdditionalApprovalRequired(t *testing.T, eventCh <-chan events.Event) {
	t.Helper()
	additional := 0
	for {
		select {
		case event := <-eventCh:
			if event.Type == events.ApprovalRequired {
				additional++
			}
		default:
			if additional != 0 {
				t.Fatalf("received %d additional approval requests", additional)
			}
			return
		}
	}
}
