package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestThirtyTurnsAfterPartialRead38s(t *testing.T) {
	rig := newCacheRig(t, 65536)
	h := runRecovery{Version: 1, Task: "earlier", Results: []recoveryResult{{ID: "receipt", Unit: "bytes", Next: 101}}}
	if err := h.save(rig.item); err != nil {
		t.Fatal(err)
	}
	if !openRecovery(rig.item).active() {
		t.Fatal("missing fixture")
	}
	for i := range 30 {
		rig.run(fmt.Sprintf("Question %d", i), fmt.Sprintf("turn-%d", i), false)
	}
	count := 0
	for _, m := range rig.item.RunMessages() {
		if m.Role == "harness" && strings.HasPrefix(m.Content, events.RecoveryNoteHeader) {
			count++
		}
	}
	if count > 1 || openRecovery(rig.item).active() {
		t.Fatalf("%d records, old task survived=%t", count, openRecovery(rig.item).active())
	}
}

func TestReplayThroughUserTurn38s(t *testing.T) {
	const words = "fixture question"
	old := events.RecoveryNoteHeader + "\n" + `{"version":1,"objective":"fixture question","steering":"fixture question","steering_evidence":"m-1","task":"prior"}`
	history := []llm.Message{{Role: "user", Content: words}, {Role: "harness", Content: old}, {Role: "assistant", Content: "answer"}, {Role: "system", Content: "legacy"}, {Role: "user", Content: "next"}}
	messages, err := llm.BuildMessageList("system", history)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(messages)
	if strings.Count(string(data), words) != 1 || strings.Contains(string(data), "steering") || messages[1].Role != "developer" || messages[4].Role != "developer" || !strings.Contains(string(data), "prior") {
		t.Fatal(string(data))
	}
}

func TestProcessRecoveryKeepsTheOpenVerificationAcrossRestart37a(t *testing.T) {
	root := t.TempDir()
	s := &session.Session{ID: "fixture", Workspace: root}
	x := &runState{s: s, runID: "before", recovery: runRecovery{Version: 1}}
	task := events.Message{ID: "objective", Role: "user", Content: "Verify the folder picker and release after verification."}
	x.recovery.begin(task.ID, x.runID, []events.Message{task})
	one, zero := int64(1), int64(0)
	verify := tools.CommandOutcome{ID: "picker", Run: "before", State: "exited", Purpose: "verification", Operation: "check-picker", Exit: &one, Next: 780}
	if !x.recordProcessOutcome(verify, "picker-output") || x.recordProcessOutcome(verify, "duplicate-wait") {
		t.Fatal("a terminal receipt was missed or counted twice")
	}
	for index := range 6 {
		x.recordCommand(tools.CommandOutcome{Run: "before", State: "exited", Purpose: "inspection", Operation: fmt.Sprintf("inspect-%d", index), Exit: &zero}, fmt.Sprintf("ancillary-%d", index))
	}
	x.recordProcessOutcome(tools.CommandOutcome{ID: "release", Run: "before", State: "launched", Purpose: "execution", Operation: "publish"}, "release-start")
	if err := x.recovery.save(s); err != nil {
		t.Fatal(err)
	}
	resumed := openRecovery(s)
	steer := events.Message{ID: "resume", Role: "user", Content: "go"}
	resumed.begin(steer.ID, "after", []events.Message{task, steer})
	if resumed.Task != task.ID || strings.Contains(resumed.note(), task.Content) || strings.Contains(resumed.note(), "steering") ||
		len(resumed.Checks) != 1 || resumed.Checks[0].Evidence != "picker-output" ||
		len(resumed.Failures) != 2 || resumed.Failures[0].Count != 1 || resumed.Failures[0].Cause != "nonzero_exit" {
		t.Fatalf("reopened recovery: %+v", resumed)
	}
	release := resumed.Commands[len(resumed.Commands)-1]
	if release.Output != "unavailable" || release.State != "unknown" || release.NextAction != "read_back_before_retry" ||
		release.Evidence != "release-start" || len(resumed.note()) > 4096 {
		t.Fatalf("interrupted process: %+v, handoff bytes=%d", release, len(resumed.note()))
	}
	x.recovery = resumed
	verify.ID, verify.Run, verify.Exit = "retry", "after", &zero
	x.recordProcessOutcome(verify, "picker-passed")
	if x.recovery.Failures[0].Resolved != "picker-passed" || x.recovery.Failures[1].Resolved != "" {
		t.Fatalf("matching verification resolved the wrong work: %+v", x.recovery.Failures)
	}
	unrelated := events.Message{ID: "new", Role: "user", Content: "New task: Inspect a different fixture."}
	x.recovery.begin(unrelated.ID, "fresh", []events.Message{task, steer, unrelated})
	if x.recovery.active() || x.recovery.Task != unrelated.ID {
		t.Fatalf("old task carried into a fresh task: %+v", x.recovery)
	}
}

func TestCompoundCheckKeepsMeasuredFailureAcrossRestart37t(t *testing.T) {
	s := &session.Session{ID: "fixture", Workspace: t.TempDir()}
	x := &runState{s: s, runID: "before", recovery: runRecovery{Version: 1}}
	task := events.Message{ID: "objective", Role: "user", Content: "Verify the fixture."}
	x.recovery.begin(task.ID, x.runID, []events.Message{task})
	zero, one := int64(0), int32(1)
	compound := tools.CommandOutcome{Run: x.runID, State: "exited", Purpose: "verification", Operation: "fixture", Exit: &zero,
		Steps: &tools.CommandSteps{Status: "mixed", Observed: 1, FirstFailed: 1, FirstExit: &one}}
	x.recordCommand(compound, "mixed-result")
	compound.Steps = &tools.CommandSteps{Status: "unknown"}
	x.recordCommand(compound, "unobserved-retry")
	if err := x.recovery.save(s); err != nil {
		t.Fatal(err)
	}
	x.recovery = openRecovery(s)
	if len(x.recovery.Checks) != 2 || x.recovery.Checks[0].Basis != "step_status" || x.recovery.Checks[0].Status != "failed" ||
		x.recovery.Checks[1].Status != "unknown" || len(x.recovery.Failures) != 1 {
		t.Fatalf("checks=%+v failures=%+v", x.recovery.Checks, x.recovery.Failures)
	}
	failure := x.recovery.Failures[0]
	if failure.Resolved != "" || failure.Cause != "command_step_failed" || failure.Command.Steps.FirstFailed != 1 {
		t.Fatalf("recorded failure = %+v", failure)
	}
	compound.Steps = &tools.CommandSteps{Status: "observed", Observed: 1}
	x.recordCommand(compound, "observed-retry")
	if x.recovery.Failures[0].Resolved != "observed-retry" {
		t.Fatalf("observed retry did not resolve the failure: %+v", x.recovery.Failures)
	}
}

func TestRetainedResultRotationAndBatchedUTF8Receipts33v(t *testing.T) {
	root := t.TempDir()
	s := &session.Session{ID: "one", Workspace: root}
	runner := &Runner{}
	body := "é中zero\nfirst unseen\nthird line\n"
	path, offset, err := runner.saveToolResult(s, body)
	if err != nil {
		t.Fatal(err)
	}
	id := s.RetainedResultID(path, offset, body)
	reader := tools.NewReadFile(config.Defaults(root).Tools.ReadFile)
	request := map[string]any{"path": id, "windows": []any{
		map[string]any{"offset": 1, "limit": 10},
		map[string]any{"line": 2, "lines": 2},
	}}
	read := reader.CallDetailed(t.Context(), s, request)
	if read.Err != nil {
		t.Fatal(read.Err)
	}
	page := read.Metadata[tools.RetainedReadMetadata].(*tools.RetainedRead)
	_, full, _ := page.Fit(-1, nil)
	if full[0].Next != 11 || full[1].Delivered[0] != (tools.ResultRange{Start: 2, End: 4}) || !full[1].End {
		t.Fatalf("unexpected receipts: %+v", full)
	}
	other := &session.Session{ID: "other", Workspace: root}
	if _, err := reader.Call(t.Context(), other, map[string]any{"path": id}); !errors.Is(err, session.ErrRetainedResultUnavailable) {
		t.Fatalf("another chat could use the reference: %v", err)
	}
	_, trimmed, _ := page.Fit(len(read.Content)-16, func(s string) int { return len(s) })
	if trimmed[0].Next < 1 || trimmed[0].Next > 11 || !trimmed[1].End && trimmed[1].Next != 2 && trimmed[1].Next != 3 {
		t.Fatalf("context trim skipped data: %+v", trimmed)
	}
	first := filepath.Join(s.ToolResultDirectory(), filepath.Base(path))
	second := filepath.Join(s.ToolResultDirectory(), "results-2.txt")
	if err := os.Truncate(first, savedToolResultSegmentBytes); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(second, savedToolResultSegmentBytes); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(first, now.Add(-time.Minute), now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	reused, _, err := runner.saveToolResult(s, strings.Repeat("x", len(body)))
	if err != nil || reused != path {
		t.Fatalf("segment did not rotate back to %s: %s %v", path, reused, err)
	}
	if _, err := reader.Call(t.Context(), s, map[string]any{"path": id}); !errors.Is(err, session.ErrRetainedResultUnavailable) {
		t.Fatalf("reused segment returned different bytes: %v", err)
	}
	if _, err := reader.Call(t.Context(), s, map[string]any{"path": path, "offset": 1}); !errors.Is(err, session.ErrRetainedResultUnavailable) {
		t.Fatalf("unverified legacy offset was accepted: %v", err)
	}
}

func TestSavedResultRecoveryKeepsCursorAndEvidenceAfterRestart33v(t *testing.T) {
	t.Run("ordinary summary", func(t *testing.T) { verifySavedResultRecovery(t, false) })
	t.Run("empty summary", func(t *testing.T) { verifySavedResultRecovery(t, true) })
}

func TestCompactionFailurePreservesTypedLimitAndUnknownCause33v(t *testing.T) {
	state := &runState{recovery: runRecovery{Results: []recoveryResult{{Evidence: "m-1"}}, Checks: []recoveryCheck{{Evidence: "m-2"}}}}
	for _, fixture := range []struct {
		err    error
		reason string
		window int
	}{
		{errors.New(`HTTP 400 {"error":{"type":"context_length_exceeded","message":"maximum context length is 8192 tokens"}}`), "context_rejected", 8192},
		{errors.New("HTTP 503 unavailable"), "transient", 0},
		{errors.New("fixture unclassified failure"), "unknown", 0},
	} {
		record := state.compactionFailure("summary", fixture.err, false)
		if record.Reason != fixture.reason || record.Window != fixture.window || strings.Join(record.References, ",") != "m-1,m-2" {
			t.Fatalf("failure record: %+v", record)
		}
	}
}

func verifySavedResultRecovery(t *testing.T, emptySummary bool) {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Context.Accounting = "estimated"
	workspace := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	const source = "é中zero\nfirst unseen\nthird line\n"
	var resultID, resumedInput, resolvedInput, freshInput string
	streams, summaries := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var request struct {
			Stream   bool          `json:"stream"`
			Messages []llm.Message `json:"messages"`
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if !request.Stream {
			summaries++
			answer := "DONE:\nOpened the result.\nNEXT:\nFinish the check.\nFILES CHANGED:\nNone.\nOPEN QUESTIONS:\nNone."
			if emptySummary {
				answer = ""
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answer}, "finish_reason": "stop"}}})
			return
		}
		streams++
		all, _ := json.Marshal(request.Messages)
		if strings.Contains(string(all), "unexpected scratch material") {
			t.Error("scratch test log appeared in a model request")
		}
		if streams >= 7 && streams <= 9 && request.Messages[len(request.Messages)-1].Role != llm.RoleTool {
			t.Error("recovery note displaced the live tool result")
		}
		switch streams {
		case 1:
			recoveryToolCall(t, w, "read", "read_file", map[string]any{"path": resultID, "offset": 1, "limit": 10})
		case 2:
			recoveryToolCall(t, w, "check", "run_script", map[string]any{"source": "verify fixture"})
		case 3, 4:
			recoveryToolCall(t, w, fmt.Sprintf("failure-%d", streams), "write_file", map[string]any{"path": "target.txt", "content": "checked"})
		case 6:
			resumedInput = string(all)
			recoveryToolCall(t, w, "resume-read", "read_file", map[string]any{"path": resultID, "offset": 11, "limit": 13})
		case 7:
			recoveryToolCall(t, w, "unrelated", "write_file", map[string]any{"path": "unrelated.txt", "content": "checked"})
		case 8:
			if !strings.Contains(string(all), "inspect_evidence") && !strings.Contains(string(all), "change_approach_or_ask") {
				t.Error("unrelated tool success closed the failure")
			}
			recoveryToolCall(t, w, "resolved", "write_file", map[string]any{"path": "target.txt", "content": "checked"})
		default:
			if streams == 9 {
				resolvedInput = string(all)
			} else if streams == 10 {
				freshInput = string(all)
			}
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}})
		}
	}))
	defer server.Close()
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", server.URL, "fixture-model"
	connection.Context.NCtx = 32768
	connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = true, true
	cfg.Connections = []config.Connection{connection}
	lookup := func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }
	configure := func() config.Config { return cfg }
	logs := filepath.Join(root, "logs")
	launch := func() (*Runner, *session.Registry, *events.Writers) {
		bus := events.NewBus()
		writers, err := events.NewWriters(logs)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { writers.Close() })
		bus.SetSink(writers.Write)
		registry := session.NewRegistry(bus, writers, lookup, 0, configure)
		registry.SetProfileRoot(root)
		return NewRunner(bus, tools.New(tools.NewReadFile(cfg.Tools.ReadFile), recoveryFixtureTool("run_script"), recoveryFixtureTool("write_file")),
			&PromptRenderer{text: "system"}, lookup, configure), registry, writers
	}
	runner, registry, journal := launch()
	first, err := registry.Create("Recovery fixture", cfg.DefaultAgentID(), workspace)
	if err != nil {
		t.Fatal(err)
	}
	first.ToolsEnabled = map[string]bool{"read_file": true, "run_script": true, "write_file": true}
	path, offset, err := runner.saveToolResult(first, source)
	if err != nil {
		t.Fatal(err)
	}
	resultID = first.RetainedResultID(path, offset, source)
	testLog := filepath.Join(first.RecoveryRecordDirectory(), "fixture-test.jsonl")
	if err := os.MkdirAll(filepath.Dir(testLog), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(testLog, []byte("{\"version\":1,\"task\":\"unexpected scratch material\"}\n{malformed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	first.Append(events.Message{ID: "task", Role: "user", Content: "Read the saved result and check the target."})
	if reason, detail, _ := runner.Run(t.Context(), first, "before"); reason != "done" {
		t.Fatalf("first run: %s %s", reason, detail)
	}
	record := openRecovery(first)
	if len(record.Results) != 1 || record.Results[0].Next != 11 || len(record.Checks) != 1 || len(record.Failures) != 1 || record.Failures[0].Count != 2 {
		t.Fatalf("checkpoint: %+v", record)
	}
	evidence, err := journal.ReadChatHistory(first.ID, record.Checks[0].Evidence, 0, 1)
	if err != nil || len(evidence.Entries) != 1 || !strings.Contains(evidence.Entries[0].Content, "fixture check passed") {
		t.Fatalf("recorded check evidence: %+v %v", evidence, err)
	}
	first.SetRunPin("task")
	x := &runState{r: runner, s: first, runID: "compression", ctx: t.Context(), connection: &connection, recovery: record,
		budget: events.Budget{UsedEst: 28000, NCtx: 32768, Ceiling: 24000, Categories: map[string]int{"system": 900}}}
	if compacted := x.compactBeforeRequest(); !compacted.Changed || summaries != 1 {
		t.Fatalf("compaction %+v, calls %d", compacted, summaries)
	}
	if emptySummary {
		data, err := os.ReadFile(first.LogPath)
		if err != nil || !strings.Contains(string(data), `"stage":"summary","reason":"empty_summary"`) {
			t.Fatalf("the retained journal lacks the typed summary failure: %v", err)
		}
	}
	if err := registry.Close(first.ID); err != nil {
		t.Fatal(err)
	}
	snapshot := first.Snapshot()
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	runner, registry, journal = launch()
	if err := journal.RetainedResults().ReclaimUnjournaled(journal.ChatDir()); err != nil {
		t.Fatal(err)
	}
	reopened, err := registry.Restore(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Reopen(reopened.ID); err != nil {
		t.Fatal(err)
	}
	reopened.Append(events.Message{ID: "reopen", Role: "user", Content: "Continue the check."})
	if reason, detail, _ := runner.Run(t.Context(), reopened, "after"); reason != "done" {
		t.Fatalf("reopened run: %s %s", reason, detail)
	}
	wants := []string{resultID, `\"path\":\"` + resultID + `\"`, `\"next\":11`, record.Checks[0].Evidence, "change_approach_or_ask"}
	if emptySummary {
		wants = append(wants, "empty_summary")
	}
	for _, want := range wants {
		if !strings.Contains(resumedInput, want) {
			t.Errorf("resumed request lacks %s", want)
		}
	}
	// Item 35b: the record shown at the run's start stays where it was sent; the
	// resolution is told after it, and the latest recovery text holds no stale advice.
	latest := resolvedInput[max(0, strings.LastIndex(resolvedInput, "Recorded run recovery")):]
	if !strings.Contains(resolvedInput, "first unseen") || !strings.Contains(latest, "resolved_by") || strings.Contains(latest, "change_approach_or_ask") {
		t.Fatal("the resumed bytes or matching resolution are missing")
	}
	freshWorkspace := filepath.Join(root, "fresh")
	if err := os.MkdirAll(freshWorkspace, 0o700); err != nil {
		t.Fatal(err)
	}
	fresh, err := registry.Create("Fresh fixture", cfg.DefaultAgentID(), freshWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	fresh.Append(events.Message{ID: "fresh-task", Role: "user", Content: "New task."})
	if reason, detail, _ := runner.Run(t.Context(), fresh, "fresh"); reason != "done" {
		t.Fatalf("fresh run: %s %s", reason, detail)
	}
	if strings.Contains(freshInput, resultID) || strings.Contains(freshInput, "Recorded run recovery") {
		t.Fatal("fresh chat inherited recovery")
	}
	t.Logf("handoff: %d estimated tokens; summary calls: %d", estimatedTokenCount(record.note()), summaries)
}

type recoveryFixtureTool string

func (f recoveryFixtureTool) Name() string           { return string(f) }
func (f recoveryFixtureTool) Description() string    { return "Fixture operation" }
func (f recoveryFixtureTool) Schema() map[string]any { return map[string]any{"type": "object"} }
func (f recoveryFixtureTool) Call(_ context.Context, s *session.Session, args map[string]any) (string, error) {
	if f == "run_script" {
		return "exit=0\nfixture check passed", nil
	}
	for _, message := range s.MessagesCopy() {
		if message.Role == "user" && message.Content == "Continue the check." {
			return "checked", nil
		}
	}
	return "", fmt.Errorf("fixture target unavailable")
}

func recoveryToolCall(t *testing.T, w http.ResponseWriter, id, name string, args map[string]any) {
	t.Helper()
	encoded, _ := json.Marshal(args)
	writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{
		"delta":         map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(encoded)}}}},
		"finish_reason": "tool_calls",
	}}})
}
