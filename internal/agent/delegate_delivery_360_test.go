package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestDelegatesDeliverInCompletionOrder360(t *testing.T) {
	requests := make(chan llm.Request, 4)
	fast, slow := make(chan struct{}), make(chan struct{})
	runner, item, bus := delegateDeliveryFixture(t, requests, func(ctx context.Context, _ *session.Session, task tools.DelegateRequest) (tools.DelegateResult, error) {
		ready := fast
		if task.Task == "slow" {
			ready = slow
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return tools.DelegateResult{Outcome: tools.DelegateCancelled}, ctx.Err()
		}
		return tools.DelegateResult{Outcome: tools.DelegateDone, Summary: task.Task + " answer"}, nil
	})
	var journal []events.Message
	bus.SetObserver(func(event events.Event) {
		if event.SessionID == item.ID && event.Type == events.MessageAppended {
			journal = append(journal, event.Data.(map[string]any)["message"].(events.Message))
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan string, 1)
	go func() { reason, _, _ := runner.Run(ctx, item, "r1"); done <- reason }()
	<-requests
	read := func() string {
		t.Helper()
		select {
		case request := <-requests:
			encoded, _ := json.Marshal(request.Messages)
			return string(encoded)
		case <-ctx.Done():
			t.Fatal("parent did not receive a request while the helper was still running")
			return ""
		}
	}
	if got := read(); !strings.Contains(got, "started: fast") || !strings.Contains(got, "started: slow") || strings.Contains(got, "fast answer") || strings.Contains(got, "slow answer") {
		t.Fatalf("first delivery: %s", got)
	}
	close(fast)
	if got := read(); !strings.Contains(got, "fast answer") || strings.Contains(got, "slow answer") {
		t.Fatalf("fast delivery: %s", got)
	}
	close(slow)
	if got := read(); !strings.Contains(got, "slow answer") {
		t.Fatalf("late delivery: %s", got)
	}
	if got := <-done; got != "done" {
		t.Fatal(got)
	}
	var originalCalls, laterAnswers int
	for _, message := range journal {
		if message.Role == "tool" && message.ToolCallID == "call-slow" {
			originalCalls++
		}
		if message.Role == llm.RoleDeveloper && strings.Contains(message.Content, "slow answer") {
			laterAnswers++
		}
	}
	if originalCalls != 1 || laterAnswers != 1 {
		t.Fatalf("replayed call results = %d, deferred answers = %d", originalCalls, laterAnswers)
	}
}

func TestDelegateStopCountsBothOrNeither360(t *testing.T) {
	for _, completed := range []bool{true, false} {
		t.Run(map[bool]string{true: "both", false: "neither"}[completed], func(t *testing.T) {
			requests := make(chan llm.Request, 4)
			entered := make(chan struct{}, 2)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			runner, item, _ := delegateDeliveryFixture(t, requests, func(ctx context.Context, _ *session.Session, task tools.DelegateRequest) (tools.DelegateResult, error) {
				entered <- struct{}{}
				<-ctx.Done()
				if completed {
					return tools.DelegateResult{Outcome: tools.DelegateDone, Summary: task.Task + " kept"}, nil
				}
				return tools.DelegateResult{Outcome: tools.DelegateCancelled}, ctx.Err()
			})
			done := make(chan struct{})
			go func() { runner.Run(ctx, item, "r1"); close(done) }()
			<-entered
			<-entered
			cancel()
			<-done
			points, ok := runner.stopping.take(item.ID, "r1")
			if !ok || points.HelpersKept+points.HelpersCancelled != 2 || (points.HelpersKept == 2) != completed {
				t.Fatalf("stop counts %+v", points)
			}
			notice := events.HumanNoticeFor(events.RunStopped, map[string]any{"reason": "aborted_mid_tool", "helpers_kept": points.HelpersKept, "helpers_cancelled": points.HelpersCancelled})
			want := "0 helper results kept, 2 cancelled"
			if completed {
				want = "2 helper results kept, 0 cancelled"
			}
			if !strings.Contains(notice.HarnessAction, want) {
				t.Fatal(notice)
			}
		})
	}
}

func TestDelegateUsageNamesEachHelper360(t *testing.T) {
	runner, item, bus := outcomeFixture(t, false, false)
	refs := map[string]int{}
	var mu sync.Mutex
	bus.SetObserver(func(event events.Event) {
		if event.SessionID == item.ID && event.Type == events.DelegatedUsage {
			data := event.Data.(map[string]any)
			ref, _ := data["ref"].(string)
			mu.Lock()
			refs[ref]++
			mu.Unlock()
		}
	})
	var tasks sync.WaitGroup
	for range 2 {
		tasks.Add(1)
		go func() {
			defer tasks.Done()
			if _, err := runner.runDelegate(context.Background(), item, tools.DelegateRequest{Task: "check the notes"}); err != nil {
				t.Error(err)
			}
		}()
	}
	tasks.Wait()
	if len(refs) != 2 || refs[""] != 0 {
		t.Fatalf("helper references %v", refs)
	}
}

func TestDelegateCheckInCountsAndClock360(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	h := helperDelivery{ref: "helper-1", started: start, lastAt: start, calls: 24, answers: 3, findings: "Checked the first file", work: "Reading the second file"}
	if note := h.checkIn(start.Add(9 * time.Minute)); note != "" {
		t.Fatal(note)
	}
	h.calls++
	for _, check := range []struct {
		when time.Time
		want string
	}{{start.Add(9 * time.Minute), "25 tool calls, 3 model answers, 9.0 minutes"}, {start.Add(19 * time.Minute), "25 tool calls, 3 model answers, 19.0 minutes"}} {
		if note := h.checkIn(check.when); !strings.Contains(note, check.want) || !strings.Contains(note, h.findings) || !strings.Contains(note, h.work) {
			t.Fatal(note)
		}
		if note := h.checkIn(check.when.Add(time.Second)); note != "" {
			t.Fatal("the check-in did not reset both thresholds", note)
		}
	}
}

func TestWaitingParentYieldsItsOnlyModelSlotToAHelper3ae(t *testing.T) {
	_, connection, parent, scheduler := schedulerFixture(t, "http://127.0.0.1:1")
	scheduler.active[parent.ID] = &activeRun{runID: "parent-run"}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	queued, done := make(chan string, 1), make(chan error, 1)
	go func() {
		release, err := scheduler.reserveHelperSlot(ctx, helperSlot{connection: connection.ID, chat: parent.ID}, func(label string) {
			queued <- label
		})
		if err == nil {
			if busy, _ := scheduler.ConnectionBusy(connection.ID); !busy {
				t.Error("the helper did not occupy the shared model slot")
			}
			release()
		}
		done <- err
	}()
	select {
	case label := <-queued:
		if !strings.HasPrefix(label, "waiting for chat: ") {
			t.Fatalf("queued helper: %s", label)
		}
	case err := <-done:
		t.Fatalf("helper bypassed the parent's slot: %v", err)
	case <-ctx.Done():
		t.Fatal("helper did not queue")
	}
	x := runState{r: scheduler.runner, s: parent, ctx: ctx, runID: "parent-run"}
	var helperErr error
	if err := x.yieldToHelpers(func() { helperErr = <-done }); err != nil || helperErr != nil {
		t.Fatalf("parent wait: %v, helper: %v", err, helperErr)
	}
	if busy, _ := scheduler.ConnectionBusy(connection.ID); !busy {
		t.Fatal("the parent did not take back its slot")
	}
}

func TestDelegateControlIsScopedToOneHelper360(t *testing.T) {
	parent, stopParent := context.WithCancel(context.Background())
	defer stopParent()
	first, stopFirst := context.WithCancel(parent)
	defer stopFirst()
	second, stopSecond := context.WithCancel(parent)
	defer stopSecond()
	x := runState{helpers: []*helperDelivery{{ref: "helper-1", cancel: stopFirst, instruction: make(chan string, 1)}, {ref: "helper-2", cancel: stopSecond, instruction: make(chan string, 1)}}}
	if _, err := x.controlHelper("instruct", "helper-2", "new direction"); err != nil {
		t.Fatal(err)
	}
	if got := <-x.helpers[1].instruction; got != "new direction" {
		t.Fatal(got)
	}
	if _, err := x.controlHelper("cancel", "helper-1", ""); err != nil || first.Err() == nil || parent.Err() != nil || second.Err() != nil {
		t.Fatalf("stop scope first=%v second=%v parent=%v control=%v", first.Err(), second.Err(), parent.Err(), err)
	}
}

func TestDelegateStopKeepsFinishedAnswer360(t *testing.T) {
	requests := make(chan llm.Request, 4)
	finished := make(chan struct{})
	slowStarted := make(chan struct{})
	runner, item, _ := delegateDeliveryFixture(t, requests, func(ctx context.Context, _ *session.Session, task tools.DelegateRequest) (tools.DelegateResult, error) {
		if task.Task == "slow" {
			close(slowStarted)
			<-ctx.Done()
			return tools.DelegateResult{Outcome: tools.DelegateCancelled, ToolCalls: 3}, ctx.Err()
		}
		close(finished)
		return tools.DelegateResult{Outcome: tools.DelegateDone, Summary: "kept answer", Files: []tools.DelegateFile{{Path: "report.txt", Bytes: 15}}}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { runner.Run(ctx, item, "r1"); close(done) }()
	<-finished
	<-slowStarted
	cancel()
	<-done
	var found string
	for _, message := range item.MessagesCopy() {
		found += message.Content + "\n"
	}
	for _, expected := range []string{"kept answer", "report.txt", "cancelled", "3 tool calls"} {
		if !strings.Contains(found, expected) {
			t.Fatalf("no %q in %s", expected, found)
		}
	}
	<-requests
	select {
	case <-requests:
	default:
	}
	item.Append(events.Message{ID: "u2", Role: "user", Content: "resume", Category: "history"})
	if reason, detail, _ := runner.Run(context.Background(), item, "r2"); reason != "done" {
		t.Fatalf("resume: %s %s", reason, detail)
	}
	request := <-requests
	if err := llm.ValidateMessageList(request.Messages); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(request.Messages)
	if !strings.Contains(string(encoded), "kept answer") || !strings.Contains(string(encoded), "report.txt") {
		t.Fatal("next request did not carry the completed helper result")
	}
}

func delegateDeliveryFixture(t *testing.T, requests chan llm.Request, run tools.DelegateRunner) (*Runner, *session.Session, *events.Bus) {
	t.Helper()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request llm.Request
		_ = json.NewDecoder(r.Body).Decode(&request)
		requests <- request
		for _, message := range request.Messages {
			if message.Role == "tool" {
				streamReply(t, w, "reviewed")
				return
			}
		}
		calls := []any{}
		for index, task := range []string{"fast", "slow"} {
			args, _ := json.Marshal(map[string]string{"task": task})
			calls = append(calls, map[string]any{"index": index, "id": "call-" + task, "type": "function", "function": map[string]any{"name": "delegate", "arguments": string(args)}})
		}
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": calls}, "finish_reason": "tool_calls"}}})
	}))
	t.Cleanup(model.Close)
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Context.Accounting, cfg.Approval.Mode = "estimated", config.ApprovalModeBoundaryOnly
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
	connection.Capabilities.NCtx, connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = 32768, true, true
	cfg.Connections = []config.Connection{connection}
	delegate := tools.NewDelegate()
	delegate.SetRunner(run)
	bus := events.NewBus()
	runner := NewRunner(bus, tools.New(delegate), &PromptRenderer{text: "system"}, func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }, func() config.Config { return cfg })
	item := &session.Session{ID: "main", ConnectionID: "main", Workspace: root, Runnable: true, ToolsEnabled: map[string]bool{"delegate": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	item.Append(events.Message{ID: "u1", Role: "user", Content: "work", Category: "history"})
	return runner, item, bus
}
