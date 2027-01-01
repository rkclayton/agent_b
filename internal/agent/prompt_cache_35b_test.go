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
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/session"
	"harness/internal/tools"
)

// cacheRig drives item 35b's replays: a stand-in model that keeps every request's
// message list as sent, a runner with the real shell, remember, call_service and
// visualization tools, and the harness's prompt_prefix reading for each request.
type cacheRig struct {
	t          *testing.T
	runner     *Runner
	item       *session.Session
	mu         sync.Mutex
	toolBodies []json.RawMessage
	bodies     [][]json.RawMessage
	prefixes   []string
	stopNext   bool
	arrived    chan struct{}
	failures   []map[string]any
}

func newCacheRig(t *testing.T, nctx int) *cacheRig {
	t.Helper()
	rig := &cacheRig{t: t, arrived: make(chan struct{}, 1)}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Tools    json.RawMessage   `json:"tools"`
			Messages []json.RawMessage `json:"messages"`
		}
		_ = json.Unmarshal(raw, &body)
		rig.mu.Lock()
		rig.toolBodies = append(rig.toolBodies, body.Tools)
		rig.bodies = append(rig.bodies, body.Messages)
		stop, script := rig.stopNext, rig.failures
		rig.stopNext = false
		rig.mu.Unlock()
		if stop {
			rig.arrived <- struct{}{}
			<-r.Context().Done()
			return
		}
		// a run walks the failure script: the step is the number of tool results after
		// its latest user message
		step := 0
		for _, message := range body.Messages {
			var head struct {
				Role string `json:"role"`
			}
			_ = json.Unmarshal(message, &head)
			switch head.Role {
			case "user":
				step = 0
			case "tool":
				step++
			}
		}
		delta, finish := map[string]any{"content": "Done."}, "stop"
		if step < len(script) {
			delta, finish = map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call-%d-%d", len(rig.bodies), step), "type": "function", "function": script[step]}}}, "tool_calls"
		}
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": finish}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 1}})
	}))
	t.Cleanup(model.Close)
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Context.Accounting = "estimated"
	cfg.Approval.Mode = config.ApprovalModeBoundaryOnly
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "stand-in"
	connection.Context.NCtx, connection.Context.ReserveOutput = nctx, 4096
	connection.Capabilities.NCtx = nctx
	connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = true, true
	cfg.Connections = []config.Connection{connection}
	bus := events.NewBus()
	bus.SetSink(func(event events.Event) error {
		if event.Type == events.ModelRequest {
			if data, ok := event.Data.(map[string]any); ok {
				rig.mu.Lock()
				rig.prefixes = append(rig.prefixes, fmt.Sprint(data["prompt_prefix"]))
				rig.mu.Unlock()
			}
		}
		return nil
	})
	saved := memory.New(root, func() config.Config { return cfg }, nil)
	toolset := tools.New(tools.NewShell(cfg.Shell), tools.NewRemember(saved, bus), tools.NewCallService(nil), tools.NewVisualization(func(*session.Session, string) (string, bool) { return "", false }))
	rig.runner = NewRunner(bus, toolset, &PromptRenderer{text: "system"}, func(string) (*config.Connection, bool) { return &connection, true }, func() config.Config { return cfg })
	enabled := map[string]bool{"shell": true, "remember": true, "call_service": true, "visualization": true}
	rig.item = &session.Session{ID: "cache-35b", AgentID: "agent_b", OwnerID: cfg.Agents[0].OwnerID, ConnectionID: "main", Workspace: t.TempDir(), Runnable: true, ToolsEnabled: enabled, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}, Budget: events.Budget{NCtx: nctx, Reserve: 4096}}
	return rig
}

// run starts a run as the scheduler does — the user's message, then the prior-run
// line when the run before did not end done — and runs it to its end.
func (rig *cacheRig) run(text, runID string, stop bool) {
	t := rig.t
	t.Helper()
	if _, err := rig.runner.AddUser(context.Background(), rig.item, text); err != nil {
		t.Fatal(err)
	}
	if previous := rig.item.Snapshot().Run; previous.LastStopReason != "" && previous.LastStopReason != "done" {
		content := priorRunLine(previous.LastStopReason, previous.LastStopDetail, "")
		rig.item.Append(events.Message{ID: rig.runner.id("m"), Role: "harness", Category: "history", Content: content})
	}
	rig.item.SetRun(session.RunState{Status: "running", RunID: runID})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var reason, detail string
	done := make(chan struct{})
	rig.mu.Lock()
	rig.stopNext = stop
	rig.mu.Unlock()
	go func() { reason, detail, _ = rig.runner.Run(ctx, rig.item, runID); close(done) }()
	if stop {
		<-rig.arrived
		cancel()
	}
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("run %s did not end", runID)
	}
	if !stop && reason != "done" {
		t.Fatalf("run %s = %s %s", runID, reason, detail)
	}
	state := rig.item.Snapshot().Run
	state.Status, state.LastStopReason, state.LastStopDetail, state.LastRunID = "idle", reason, detail, runID
	rig.item.SetRun(state)
}

// report diffs each request against the one before: "appends only", or the first
// message that changed with both versions.
func (rig *cacheRig) report() (string, []int) {
	rig.mu.Lock()
	defer rig.mu.Unlock()
	var out strings.Builder
	var changed []int
	for index := 1; index < len(rig.bodies); index++ {
		previous, next := rig.bodies[index-1], rig.bodies[index]
		at := -1
		for position := range previous {
			if position >= len(next) || string(previous[position]) != string(next[position]) {
				at = position
				break
			}
		}
		fmt.Fprintf(&out, "request %d: prefix=%q", index+1, rig.prefixes[index])
		if at < 0 {
			out.WriteString(" appends only\n")
			continue
		}
		changed = append(changed, index+1)
		after := ""
		if at < len(next) {
			after = string(next[at])
		}
		fmt.Fprintf(&out, " first changed message %d\n  before: %.240s\n  after:  %.240s\n", at, previous[at], after)
	}
	return out.String(), changed
}

func (rig *cacheRig) sent(substring string) bool {
	rig.mu.Lock()
	defer rig.mu.Unlock()
	for _, body := range rig.bodies {
		for _, message := range body {
			if strings.Contains(string(message), substring) {
				return true
			}
		}
	}
	return false
}

var cacheFailureScript = []map[string]any{
	{"name": "visualization", "arguments": `{"view":"bar","result_id":"missing-result","label":"absent","value":"absent"}`},
	{"name": "shell", "arguments": `{"command":"exit 1","purpose":"fixture failure"}`},
	{"name": "call_service", "arguments": `{"service":"absent","method":"GET","path":"x"}`},
	{"name": "remember", "arguments": `{"history":"absent"}`},
}

// Item 35b checks 1 and 2: a chat with one stopped run, then two runs that each call a
// failing visualization, shell, call_service and remember, then end. Every request
// after the first only adds to the one before, and the harness reads it so; the model
// is still told about the stop and given the recovery record. The diffs before the
// change are logs/evidence/35b-w0-before.txt (run with AGENTB_35B_EVIDENCE set).
func TestEveryRequestOnlyAddsToTheOneBefore35b(t *testing.T) {
	rig := newCacheRig(t, 32768)
	rig.failures = cacheFailureScript
	rig.run("Check the monitoring service.", "r1", true)
	rig.run("Try again and chart it.", "r2", false)
	rig.run("Now chart it once more.", "r3", false)
	report, changed := rig.report()
	t.Log("\n" + report)
	if out := os.Getenv("AGENTB_35B_EVIDENCE"); out != "" {
		_ = os.MkdirAll(filepath.Dir(out), 0o755)
		_ = os.WriteFile(out, []byte(report), 0o644)
	}
	if len(rig.bodies) < 10 {
		t.Fatalf("only %d requests were made", len(rig.bodies))
	}
	if len(changed) > 0 {
		t.Fatalf("requests %v changed text the server had already read", changed)
	}
	for index, prefix := range rig.prefixes[1:] {
		if prefix != "Previous prompt inputs matched" {
			t.Fatalf("request %d prompt_prefix = %q", index+2, prefix)
		}
	}
	for _, told := range []string{"The prior run was stopped by you.", "The prior run was stopped. The full abort record remains in the chat."} {
		if !rig.sent(told) {
			t.Fatalf("the model was not told %q", told)
		}
	}
}

// Item 35b check 3: a new run in a chat holding 100,000 tokens of history only adds to
// the last request of the run before.
func TestANewRunInALongChatOnlyAddsItsMessage35b(t *testing.T) {
	rig := newCacheRig(t, 262144)
	turn := strings.Repeat("A line of retained history for the long chat. ", 80)
	for index := 0; estimatedTokenCount(strings.Repeat(turn, index)) < 100000; index += 2 {
		rig.item.Append(events.Message{ID: fmt.Sprintf("h-u-%d", index), Role: "user", Category: "history", Content: turn},
			events.Message{ID: fmt.Sprintf("h-a-%d", index), Role: "assistant", Category: "history", Content: turn})
	}
	// the runs before leave failures; the history still shows them, so nothing repeats them
	rig.failures = cacheFailureScript
	rig.run("First question.", "r1", false)
	rig.run("Second question.", "r2", false)
	rig.failures = nil
	rig.run("Third question.", "r3", false)
	report, changed := rig.report()
	if len(changed) > 0 {
		t.Fatalf("changed=%v\n%s", changed, report)
	}
	for index, prefix := range rig.prefixes[1:] {
		if prefix != "Previous prompt inputs matched" {
			t.Fatalf("request %d prompt_prefix = %q", index+2, prefix)
		}
	}
	previous, next := rig.bodies[len(rig.bodies)-2], rig.bodies[len(rig.bodies)-1]
	added := ""
	for _, message := range next[len(previous):] {
		added += string(message)
	}
	if !strings.Contains(added, "Third question.") || strings.Contains(added, recoveryNotePrefix) {
		t.Fatalf("the new run's request did not add only its message at the end: %.400s", added)
	}
}
