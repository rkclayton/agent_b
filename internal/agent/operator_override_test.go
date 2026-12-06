package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
		done <- result{content: outcome.Content, ok: outcome.OK, operatorContext: outcome.OperatorContext}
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
		denialReported := strings.Contains(got.note, "denied by the user") && strings.Contains(got.content, "[harness: user-identity override was offered and denied by the user]")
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
	if !got.ok || !strings.Contains(got.note, "override succeeded; exact tool call rerun once") || strings.Contains(got.content, "override succeeded") || tool.overrideCalls != 1 {
		t.Fatalf("result=%#v override calls=%d", got, tool.overrideCalls)
	}
}

// Item 34w (audit row 8): no button on a Run-as-you file card sends "run", so the
// gate refuses it; "Just once" covers only its own call and the next call asks.
func TestFileToolCardRefusesRunAndOnceCoversOneCall(t *testing.T) {
	bus := events.NewBus()
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	cfg := config.Defaults(t.TempDir())
	cfg.Shell.ServiceAccount.Enabled = true
	tool := &overrideTestTool{name: "read_file"}
	runner := &Runner{bus: bus, tools: tools.New(tool), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "session", Workspace: t.TempDir(), Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"read_file": true}}
	done := make(chan tools.CallOutcome, 1)
	go func() {
		done <- runner.executeTool(context.Background(), s, "run-1", "call-1", "read_file", map[string]any{"path": `C:\outside.txt`})
	}()
	nextApprovalEvent(t, eventCh)
	if err := runner.gate.Decide(s.ID, "call-1:operator", "run"); err == nil {
		t.Fatal("the card accepted run, which no button on it sends")
	}
	if err := runner.gate.Decide(s.ID, "call-1:operator", "once"); err != nil {
		t.Fatal(err)
	}
	if outcome := <-done; !outcome.OK || !outcome.OperatorContext {
		t.Fatalf("first=%+v", outcome)
	}
	done = make(chan tools.CallOutcome, 1)
	go func() {
		done <- runner.executeTool(context.Background(), s, "run-1", "call-2", "read_file", map[string]any{"path": `C:\other.txt`})
	}()
	nextApprovalEvent(t, eventCh)
	if err := runner.gate.Decide(s.ID, "call-2:operator", "deny"); err != nil {
		t.Fatal(err)
	}
	if second := <-done; second.OK && second.OperatorContext {
		t.Fatalf("a once answer covered a second call: %+v", second)
	}
}

func TestFileToolSessionGrantPersistsAcrossRunsAndLapsesOnClose(t *testing.T) {
	bus := events.NewBus()
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	cfg := config.Defaults(t.TempDir())
	cfg.Shell.ServiceAccount.Enabled = true
	tool := &overrideTestTool{name: "write_file"}
	runner := &Runner{bus: bus, tools: tools.New(tool), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "session", Workspace: t.TempDir(), Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"write_file": true}}
	done := make(chan tools.CallOutcome, 1)
	go func() {
		done <- runner.executeTool(context.Background(), s, "run-1", "call-1", "write_file", map[string]any{"path": `C:\outside.txt`})
	}()
	nextApprovalEvent(t, eventCh)
	if err := runner.gate.Decide(s.ID, "call-1:operator", "session"); err != nil {
		t.Fatal(err)
	}
	<-done
	second := runner.executeTool(context.Background(), s, "run-2", "call-2", "write_file", map[string]any{"path": `C:\other.txt`})
	if !second.OK || !second.OperatorContext || tool.normalCalls != 1 || tool.overrideCalls != 2 {
		t.Fatalf("session grant did not cross runs: %+v normal=%d operator=%d", second, tool.normalCalls, tool.overrideCalls)
	}
	runner.LapseSessionGrants(s.ID)
	foundGrant, foundLapse := false, false
	for len(eventCh) > 0 {
		event := <-eventCh
		data, _ := event.Data.(map[string]any)
		if event.Type == events.FileGrant && data["run_id"] == "run-1" && data["scope"] == "session" && data["identity"] == "operator" {
			foundGrant = true
		}
		if event.Type == events.FileGrantLapsed && data["run_id"] == "run-1" && data["scope"] == "session" && data["identity"] == "operator" && data["reason"] == "session closed" {
			foundLapse = true
		}
	}
	if !foundGrant || !foundLapse {
		t.Fatalf("file session grant events grant=%t lapse=%t", foundGrant, foundLapse)
	}
}

// Item 34w (audit row 1): "Yes, for this chat" on a Run-as-you card raised for a
// file tool covers later file calls in the chat; a shell call is another kind of
// tool and raises its own card instead of running as the user.
func TestRunAsYouChatGrantCoversOnlyItsKindOfTool(t *testing.T) {
	bus := events.NewBus()
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	cfg := config.Defaults(t.TempDir())
	cfg.Shell.ServiceAccount.Enabled = true
	fileTool := &overrideTestTool{name: "read_file"}
	shellTool := &overrideTestTool{name: "shell"}
	runner := &Runner{bus: bus, tools: tools.New(fileTool, shellTool), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "session", Workspace: t.TempDir(), Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"read_file": true, "shell": true}}
	done := make(chan tools.CallOutcome, 1)
	go func() {
		done <- runner.executeTool(context.Background(), s, "run-1", "call-1", "read_file", map[string]any{"path": `C:\outside.txt`})
	}()
	nextApprovalEvent(t, eventCh)
	if err := runner.gate.Decide(s.ID, "call-1:operator", "session"); err != nil {
		t.Fatal(err)
	}
	if outcome := <-done; !outcome.OK || !outcome.OperatorContext {
		t.Fatalf("file outcome=%+v", outcome)
	}
	again := runner.executeTool(context.Background(), s, "run-2", "call-2", "read_file", map[string]any{"path": `C:\other.txt`})
	if !again.OK || !again.OperatorContext || fileTool.overrideCalls != 2 {
		t.Fatalf("a later file call was not covered: %+v operator=%d", again, fileTool.overrideCalls)
	}
	if runner.hasIdentityChatGrant(s.ID, "commands") {
		t.Fatal("a file card's chat grant reached the command tools")
	}
	shellDone := make(chan tools.CallOutcome, 1)
	go func() {
		shellDone <- runner.executeTool(context.Background(), s, "run-3", "call-3", "shell", map[string]any{"command": "whoami"})
	}()
	select {
	case <-shellDone:
		if shellTool.overrideCalls != 0 {
			t.Fatalf("the shell call ran as the user without a card: operator=%d", shellTool.overrideCalls)
		}
	case event := <-eventCh:
		for event.Type != events.ApprovalRequired {
			event = <-eventCh
		}
		if err := runner.gate.Decide(s.ID, "call-3:operator", "deny"); err != nil {
			t.Fatal(err)
		}
		<-shellDone
		if shellTool.overrideCalls != 0 {
			t.Fatalf("a denied shell card still ran as the user: %d", shellTool.overrideCalls)
		}
	}
}

func TestFileGrantToolContractNeverIncludesShell(t *testing.T) {
	want := map[string]bool{
		"read_file": true, "list_dir": true, "write_file": true, "edit_file": true,
		"search_text": true, "find_files": true,
	}
	for _, name := range []string{"read_file", "list_dir", "write_file", "edit_file", "search_text", "shell", "remember", "recall", "fetch_url", "web_search", "find_files", "run_script", "call_service"} {
		if got := fileGrantTool(name); got != want[name] {
			t.Errorf("fileGrantTool(%q)=%t, want %t", name, got, want[name])
		}
	}
}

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

func TestFailedApprovedOverrideIsLabeledOperatorContext(t *testing.T) {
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
			cfg.Shell.ServiceAccount.Enabled = false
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
			if outcome.OK || !outcome.OperatorContext || tool.overrideCalls != 1 || hasNote != tc.wantNote {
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
	if !strings.Contains(got, "override succeeded") || !strings.Contains(got, "completed with no output") || strings.Contains(got, "Access to the path is denied") {
		t.Fatalf("ambiguous empty override result: %q", got)
	}
}

func TestBoundaryOnlyIdentityWrappedFileDenialRequiresOneExplicitOperatorRetry(t *testing.T) {
	for _, decision := range []string{"deny", "once"} {
		t.Run(decision, func(t *testing.T) {
			workspace := t.TempDir()
			bus := events.NewBus()
			eventCh, unsubscribe := bus.Subscribe()
			defer unsubscribe()
			cfg := config.Defaults(workspace)
			cfg.Approval.Mode = config.ApprovalModeBoundaryOnly
			cfg.Shell.ServiceAccount.Enabled = true
			identity := tools.NewFileIdentity(nil)
			identity.Configure(cfg)
			coordinator := tools.NewFileCoordinator(session.NewWorkspaceRegistry(), func(id string) string { return id }, bus)
			wrapped := &countedIdentityTool{tool: identity.Wrap(tools.NewWriteFile(coordinator))}
			runner := &Runner{bus: bus, tools: tools.New(wrapped), cfg: func() config.Config { return cfg }}
			runner.gate = NewGate(bus, runner.cfg)
			s := &session.Session{
				ID:           "session",
				Workspace:    workspace,
				Run:          session.RunState{Status: "running"},
				ToolsEnabled: map[string]bool{"write_file": true},
				LastSeen:     map[string]time.Time{},
			}
			path := filepath.Join(workspace, "identity-write.txt")
			done := make(chan tools.CallOutcome, 1)
			go func() {
				done <- runner.executeTool(context.Background(), s, "run", "call", "write_file", map[string]any{"path": path, "content": "operator write"})
			}()

			var required events.Event
			select {
			case required = <-eventCh:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for boundary escape")
			}
			data, ok := required.Data.(map[string]any)
			if required.Type != events.ApprovalRequired || !ok || data["boundary_escape"] != true || data["call_id"] != "call:operator" {
				t.Fatalf("first approval event=%#v", required)
			}
			if wrapped.normalCalls != 1 || wrapped.overrideCalls != 0 {
				t.Fatalf("before decision normal=%d operator=%d", wrapped.normalCalls, wrapped.overrideCalls)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("file changed before decision: %v", err)
			}
			if err := runner.gate.Decide(s.ID, "call:operator", decision); err != nil {
				t.Fatal(err)
			}
			var outcome tools.CallOutcome
			select {
			case outcome = <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for boundary decision")
			}
			if decision == "deny" {
				if outcome.OK || outcome.OperatorContext || wrapped.overrideCalls != 0 {
					t.Fatalf("denied outcome=%+v operator calls=%d", outcome, wrapped.overrideCalls)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("denied call changed file: %v", err)
				}
				assertNoAdditionalApprovalRequired(t, eventCh)
				return
			}
			if !outcome.OK || !outcome.OperatorContext || wrapped.overrideCalls != 1 {
				t.Fatalf("approved outcome=%+v operator calls=%d", outcome, wrapped.overrideCalls)
			}
			content, err := os.ReadFile(path)
			if err != nil || string(content) != "operator write" {
				t.Fatalf("operator write content=%q err=%v", content, err)
			}
			assertNoAdditionalApprovalRequired(t, eventCh)
		})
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
