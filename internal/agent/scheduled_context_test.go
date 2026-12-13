package agent

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestScheduledGuidanceTracksExecutionPolicy37i(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeOff
	r := NewRunner(events.NewBus(), tools.New(), nil, nil, func() config.Config { return cfg })
	chat := &session.Session{ID: "fixture", Unattended: true}
	ctx := session.WithScheduledRun(t.Context())
	names := []string{"read_file", "shell", "run_script", "ask", "call_service"}
	guidance := func(unavailable bool) string { return r.scheduledGuidance(ctx, chat, names, unavailable) }
	assertText := func(text, want string) {
		t.Helper()
		if !strings.Contains(text, want) {
			t.Fatalf("guidance lacks %q:\n%s", want, text)
		}
	}

	before := guidance(false)
	assertText(before, "Approvals are unavailable in unattended runs.")
	assertText(before, "Routine policy approvals are off.")
	assertText(before, "if this chat reads outside content")
	assertText(before, "call_service aggregate")
	chat.MarkOutsideContent("a web page")
	assertText(guidance(false), "This chat has received outside content.")

	off := false
	cfg.Shell.AskUntrustedOperator = &off
	if strings.Contains(guidance(false), "received outside content") {
		t.Fatal("guidance ignored the explicit command confirmation setting")
	}
	cfg.Approval.Mode = config.ApprovalModeMutating
	assertText(guidance(false), "normally asks before: shell, run_script.")
	cfg.Approval.Mode = config.ApprovalModeAll
	all := guidance(false)
	assertText(all, "normally asks before: read_file, shell, run_script, call_service.")
	if strings.Contains(all, "Saved JSON arithmetic uses") {
		t.Fatal("guidance offered an approval-dependent alternative in approval mode all")
	}
	cfg.Approval.Mode = config.ApprovalModeOff
	cfg.Shell.ServiceAccount.Enabled = true
	unavailable := guidance(true)
	assertText(unavailable, "The service identity is unavailable.")
	if strings.Contains(unavailable, "Saved JSON arithmetic uses") {
		t.Fatal("guidance offered a tool that requires an unavailable service identity")
	}
	assertText(scheduledPolicyDenial(ctx, chat), "run the step attended")
	chat.Unattended = false
	assertText(guidance(false), "can wait for approval in its chat")
	if text := scheduledPolicyDenial(ctx, chat); text != "error: call denied by user" {
		t.Fatalf("attended refusal wording changed: %s", text)
	}
}

func TestScheduledGuidanceSurvivesContextCompaction37i(t *testing.T) {
	var sawScheduledRequest atomic.Bool
	runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, request *http.Request) {
		data, err := io.ReadAll(request.Body)
		if err != nil {
			t.Error(err)
		}
		if strings.Contains(string(data), "Approvals are unavailable in unattended runs.") && strings.Contains(string(data), "reference_only") {
			sawScheduledRequest.Store(true)
		}
		answer36n(t)(w, request)
	}, func(*config.Config) {})
	defer closeServer()
	runner.tools = tools.New(&runScriptPolicyTool{})
	item.ToolsEnabled["run_script"] = true
	item.Unattended = true
	connection, _ := runner.connection("main")
	connection.Context.CompactAtPct = .65
	off := 0.0
	connection.Context.CompactWhenDonePct = &off
	fill36n(t, runner, item, .72)
	seen := watch36n(runner)
	if reason, detail, _ := runner.Run(session.WithScheduledRun(t.Context()), item, "r1"); reason != "done" {
		t.Fatalf("%s: %s", reason, detail)
	}
	if len(seen.triggers) == 0 || !sawScheduledRequest.Load() {
		t.Fatalf("scheduled request did not keep its guidance through compaction: %v", seen.triggers)
	}
}

func TestScheduledToolReferenceDoesNotRunTheTool37i(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeAll
	script := &runScriptPolicyTool{}
	registry := tools.New(script, tools.NewCallService(nil))
	r := NewRunner(events.NewBus(), registry, nil, nil, func() config.Config { return cfg })
	ctx := session.WithScheduledRun(t.Context())
	names := map[string]bool{"run_script": true, "call_service": true}
	compact, references := tools.CompactSchemas(registry.Schemas(names))
	if len(compact) != 2 || references["run_script"] == nil || references["call_service"] == nil {
		t.Fatalf("compact declarations lost a permitted tool: %v", compact)
	}
	chat := &session.Session{ID: "fixture", Unattended: true}
	x := runState{r: r, s: chat, ctx: ctx, scheduled: true, connection: &cfg.Connections[0], schemaReferences: references}
	reference := runToolResult{call: events.ToolCall{ID: "ref", Name: "run_script"}, args: map[string]any{"reference_only": true}}
	x.runRawTool(&reference)
	if !reference.ok || !strings.Contains(reference.content, "[run_script reference]") || script.calls != 0 || len(chat.BoundaryHits()) != 0 {
		t.Fatalf("reference did not stay read-only: ok %t, calls %d, content %q", reference.ok, script.calls, reference.content)
	}
	mixed := runToolResult{call: events.ToolCall{ID: "mixed", Name: "run_script"}, args: map[string]any{"reference_only": true, "source": "fixture"}}
	x.runRawTool(&mixed)
	if mixed.ok || mixed.failureClass != ClassInvalidArgs || script.calls != 0 {
		t.Fatalf("mixed lookup ran a tool: %+v", mixed)
	}
	denied := r.executeTool(ctx, chat, "run", "actual", "run_script", map[string]any{"language": "powershell", "source": "Write-Output fixture"})
	if denied.OK || !strings.Contains(denied.Content, "approval is unavailable") || script.calls != 0 || len(chat.BoundaryHits()) != 1 {
		t.Fatalf("actual execution did not respect the same unattended boundary: %+v, calls %d", denied, script.calls)
	}
}
