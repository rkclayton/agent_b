package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

// cardRig is two chats on one model connection (limit one) whose every run asks
// for list_dir under approval mode "all", so each run pauses on a card.
type cardRig struct {
	t         *testing.T
	scheduler *Scheduler
	runner    *Runner
	a, b      *session.Session
	mu        sync.Mutex
	cards     map[string]string // session -> call id of its live card
	stopped   map[string]int
	queuedFor map[string]map[string]any
	results   []map[string]any
	changed   chan struct{}
}

func newCardRig(t *testing.T) *cardRig {
	t.Helper()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "text/event-stream")
		var delta map[string]any
		finish := "stop"
		if n := len(body.Messages); n > 0 && body.Messages[n-1].Role == "tool" {
			delta = map[string]any{"content": "done"}
		} else {
			delta = map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call-%d", time.Now().UnixNano()), "type": "function", "function": map[string]any{"name": "list_dir", "arguments": `{"path":"."}`}}}}
			finish = "tool_calls"
		}
		chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": finish}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	}))
	t.Cleanup(model.Close)
	workspace := t.TempDir()
	cfg := config.Defaults(workspace)
	cfg.Context.Accounting = "estimated"
	cfg.Approval.Mode = config.ApprovalModeAll
	cfg.Run.MaxConcurrent = 2
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
	connection.Context.NCtx, connection.Context.ReserveOutput = 32768, 8192
	connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = true, true
	connection.Capabilities.OverflowBehavior = "error"
	cfg.Connections = []config.Connection{connection}
	rig := &cardRig{t: t, cards: map[string]string{}, stopped: map[string]int{}, queuedFor: map[string]map[string]any{}, changed: make(chan struct{}, 64)}
	bus := events.NewBus()
	bus.SetSink(func(event events.Event) error {
		rig.mu.Lock()
		switch event.Type {
		case events.ApprovalRequired:
			rig.cards[event.SessionID] = event.Data.(map[string]any)["call_id"].(string)
		case events.ApprovalDecided:
			delete(rig.cards, event.SessionID)
		case events.RunStopped:
			rig.stopped[event.SessionID]++
			t.Logf("run.stopped %s %v", event.SessionID, event.Data)
		case events.RunQueued:
			rig.queuedFor[event.SessionID] = event.Data.(map[string]any)
		case events.ToolResult:
			rig.results = append(rig.results, event.Data.(map[string]any))
		}
		rig.mu.Unlock()
		select {
		case rig.changed <- struct{}{}:
		default:
		}
		return nil
	})
	writers, err := events.NewWriters(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { writers.Close() })
	lookup := func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }
	current := func() config.Config { return cfg }
	registry := session.NewRegistry(bus, writers, lookup, 0, current)
	rig.a, _ = registry.Create("a", connection.ID, workspace)
	rig.b, _ = registry.Create("b", connection.ID, workspace)
	if rig.a == nil || rig.b == nil {
		t.Fatal("sessions were not created")
	}
	rig.runner = NewRunner(bus, tools.New(tools.NewListDir(cfg.Tools.ListDir)), &PromptRenderer{text: "system"}, lookup, current)
	rig.scheduler = NewScheduler(rig.runner, registry, bus, current)
	return rig
}

// until waits for a condition on the rig's recorded events.
func (rig *cardRig) until(what string, ok func() bool) {
	rig.t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		rig.mu.Lock()
		done := ok()
		rig.mu.Unlock()
		if done {
			return
		}
		select {
		case <-rig.changed:
		case <-time.After(50 * time.Millisecond):
		case <-deadline:
			rig.t.Fatalf("timed out waiting for %s (cards %v, stopped %v)", what, rig.cards, rig.stopped)
		}
	}
}

func (rig *cardRig) answer(item *session.Session) {
	rig.t.Helper()
	rig.mu.Lock()
	callID := rig.cards[item.ID]
	rig.mu.Unlock()
	if err := rig.runner.Gate().Decide(item.ID, callID, "once"); err != nil {
		rig.t.Fatalf("answer %s: %v", item.ID, err)
	}
}

// Item 2fs: a run paused on an unanswered card holds no model slot, so another
// chat on the same connection runs; answering re-acquires the slot. The v0.70.2/W1
// question — can re-acquiring deadlock with a queued run that raises its own
// card? — is answered by driving exactly that: B is admitted while A waits,
// B pauses on its own card, and the two are answered in both orders.
func TestACardNobodyAnswersDoesNotHoldTheModel(t *testing.T) {
	for _, order := range []string{"a-then-b", "b-then-a"} {
		t.Run(order, func(t *testing.T) {
			rig := newCardRig(t)
			if _, err := rig.scheduler.Submit(context.Background(), rig.a.ID, "list the folder"); err != nil {
				t.Fatal(err)
			}
			rig.until("A's card", func() bool { return rig.cards[rig.a.ID] != "" })
			if _, err := rig.scheduler.Submit(context.Background(), rig.b.ID, "list the folder"); err != nil {
				t.Fatal(err)
			}
			rig.until("B running to its own card while A's card waits", func() bool { return rig.cards[rig.b.ID] != "" })
			first, second := rig.a, rig.b
			if order == "b-then-a" {
				first, second = rig.b, rig.a
			}
			rig.answer(first)
			rig.until("the first answered run to finish", func() bool { return rig.stopped[first.ID] == 1 })
			if second.Snapshot().Run.Status != "paused" {
				t.Fatalf("the unanswered run is %q, want paused", second.Snapshot().Run.Status)
			}
			rig.answer(second)
			rig.until("the second answered run to finish", func() bool { return rig.stopped[second.ID] == 1 })
			for _, item := range []*session.Session{rig.a, rig.b} {
				if run := item.Snapshot().Run; run.Status != "idle" || run.LastStopReason != "done" {
					t.Fatalf("%s ended %s/%s", item.ID, run.Status, run.LastStopReason)
				}
			}
		})
	}
}

// Answered while another run holds the model, a paused run waits for the slot
// rather than calling the model alongside it, then finishes.
func TestAnAnsweredRunWaitsForTheModelItReleased(t *testing.T) {
	rig := newCardRig(t)
	if _, err := rig.scheduler.Submit(context.Background(), rig.a.ID, "list the folder"); err != nil {
		t.Fatal(err)
	}
	rig.until("A's card", func() bool { return rig.cards[rig.a.ID] != "" })
	// B holds the model: an active run that is not paused.
	rig.scheduler.mu.Lock()
	holder := &activeRun{runID: "held", done: make(chan struct{})}
	rig.scheduler.active[rig.b.ID] = holder
	rig.scheduler.mu.Unlock()
	rig.answer(rig.a)
	time.Sleep(300 * time.Millisecond)
	rig.mu.Lock()
	finishedEarly := rig.stopped[rig.a.ID]
	rig.mu.Unlock()
	if finishedEarly != 0 {
		t.Fatal("the answered run called the model while another run held its only slot")
	}
	if data := rig.queuedFor[rig.a.ID]; data == nil || data["behind"] != "agent_b" {
		t.Fatalf("the waiting run's run.queued = %v, want behind agent_b", data)
	}
	rig.scheduler.mu.Lock()
	delete(rig.scheduler.active, rig.b.ID)
	rig.scheduler.drainLocked()
	rig.scheduler.mu.Unlock()
	rig.until("A to finish once the slot is free", func() bool { return rig.stopped[rig.a.ID] == 1 })
}

// v0.70.2 cold review: an answered run whose own model has a free slot takes it
// at once, even while another answered run waits for a different, busy model.
func TestAnAnsweredRunIsNotHeldBehindAWaiterForAnotherModel(t *testing.T) {
	workspace := t.TempDir()
	cfg := config.Defaults(workspace)
	cfg.Run.MaxConcurrent = 4
	first := cfg.Connections[0]
	second := first
	second.ID, second.Label = "second", "second"
	cfg.Connections = []config.Connection{first, second}
	bus := events.NewBus()
	writers, err := events.NewWriters(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	lookup := func(id string) (*config.Connection, bool) {
		for index := range cfg.Connections {
			if cfg.Connections[index].ID == id {
				return &cfg.Connections[index], true
			}
		}
		return nil, false
	}
	current := func() config.Config { return cfg }
	registry := session.NewRegistry(bus, writers, lookup, 0, current)
	holder, _ := registry.Create("holder", first.ID, workspace)
	waitingA, _ := registry.Create("waiting-a", first.ID, workspace)
	answeredB, _ := registry.Create("answered-b", second.ID, workspace)
	scheduler := NewScheduler(NewRunner(bus, tools.New(), &PromptRenderer{text: "system"}, lookup, current), registry, bus, current)
	scheduler.mu.Lock()
	scheduler.active[holder.ID] = &activeRun{runID: "r-holder"}
	scheduler.active[waitingA.ID] = &activeRun{runID: "r-a"}
	scheduler.active[answeredB.ID] = &activeRun{runID: "r-b"}
	scheduler.paused[waitingA.ID], scheduler.paused[answeredB.ID] = true, true
	scheduler.resuming = []resumeWaiter{{sessionID: waitingA.ID, ready: make(chan struct{})}}
	scheduler.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := scheduler.reacquireAfterCard(ctx, answeredB.ID, "r-b"); err != nil {
		t.Fatalf("the run on the free model waited behind the other model's waiter: %v", err)
	}
	scheduler.mu.Lock()
	defer scheduler.mu.Unlock()
	if scheduler.paused[answeredB.ID] || len(scheduler.resuming) != 1 || scheduler.resuming[0].sessionID != waitingA.ID {
		t.Fatalf("paused=%v resuming=%v", scheduler.paused, scheduler.resuming)
	}
	// A late hook from an earlier run of the same chat touches nothing.
	scheduler.mu.Unlock()
	scheduler.releaseForCard(answeredB.ID, "r-old")
	scheduler.mu.Lock()
	if scheduler.paused[answeredB.ID] {
		t.Fatal("a stale run's card released the running run's slot")
	}
}

// Item 363 (c): a call that waited for the person reports the time it ran, and the wait as its
// own figure; a call that did not wait has no wait figure.
func TestAStepsTimeLeavesOutItsWaitForApproval363(t *testing.T) {
	rig := newCardRig(t)
	if _, err := rig.scheduler.Submit(context.Background(), rig.a.ID, "list the folder"); err != nil {
		t.Fatal(err)
	}
	rig.until("the card", func() bool { return rig.cards[rig.a.ID] != "" })
	time.Sleep(1500 * time.Millisecond)
	rig.answer(rig.a)
	rig.until("the run to finish", func() bool { return rig.stopped[rig.a.ID] == 1 })
	rig.mu.Lock()
	defer rig.mu.Unlock()
	if len(rig.results) != 1 {
		t.Fatalf("results=%v", rig.results)
	}
	data := rig.results[0]
	ms, _ := data["ms"].(int64)
	waited, _ := data["approval_wait_ms"].(int64)
	if waited < 1400 || ms >= 1000 {
		t.Fatalf("the step reads %d ms with %d ms of waiting; want under 1 s, and the wait apart", ms, waited)
	}
	if len(rig.runner.gate.waited) != 0 {
		t.Fatalf("a taken wait was kept: %v", rig.runner.gate.waited)
	}
	rig.runner.gate.noteWaited("x", "y", time.Second)
	if got := rig.runner.gate.takeWaited("x", "y"); got != time.Second || rig.runner.gate.takeWaited("x", "y") != 0 {
		t.Fatalf("take=%v", got)
	}
	for index := range waitedKept + 10 {
		rig.runner.gate.noteWaited("s", fmt.Sprint(index), time.Millisecond)
	}
	if len(rig.runner.gate.waited) > waitedKept {
		t.Fatalf("waits not taken grew to %d", len(rig.runner.gate.waited))
	}
}
