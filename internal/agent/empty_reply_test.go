package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestProviderOverloadIsRetried2rr(t *testing.T) {
	if !retryableModelCall(fmt.Errorf("chat stream HTTP 529: overloaded")) {
		t.Fatal("provider overload was not retryable")
	}
	if retryableModelCall(fmt.Errorf("chat stream HTTP 401: refused")) {
		t.Fatal("refused key was retryable")
	}
}

func TestOpenTasksRemindOnlyAfterChanges748(t *testing.T) {
	for _, tc := range []struct {
		name, reason, detail string
		requests, reminders  int
	}{
		{"cleared by tool", "done", "", 3, 1},
		{"unchanged after a tool", "done", "", 3, 1},
		{"changed by a tool", "done", "", 4, 2},
		{"changed without calls", "done", "", 5, 4},
		{"empty", "done", "", 1, 0},
		{"open tasks after empty reply", "done", "", 2, 1},
		{"open tasks after reasoning only", "done", "", 2, 1},
		{"consecutive empty replies", "tasks_stuck", "two reminders", 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			emptyFirst := strings.HasPrefix(tc.name, "open tasks after")
			var chat *session.Session
			var requests atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				turn := requests.Add(1)
				// item 3c9: the run itself makes its tasks; a list it found is not reminded
				if turn == 1 && emptyFirst {
					chat.SetTaskItems([]events.TaskItem{{Text: "First task", Status: "pending"}, {Text: "Second task", Status: "pending"}})
				} else if turn == 1 && tc.name != "empty" {
					chat.SetTaskItems([]events.TaskItem{{Text: "First task", Status: "done"}, {Text: "Second task", Status: "pending"}})
				}
				if (emptyFirst && turn == 1) || tc.name == "consecutive empty replies" {
					delta := map[string]any{}
					if tc.name == "open tasks after reasoning only" {
						delta["reasoning_content"] = "I will continue the work."
					}
					w.Header().Set("Content-Type", "text/event-stream")
					writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": "stop"}}})
					return
				}
				if emptyFirst && turn == 2 {
					body, _ := io.ReadAll(r.Body)
					if !bytes.Contains(body, []byte("Tasks still open:")) || !bytes.Contains(body, []byte("First task")) || !bytes.Contains(body, []byte("Second task")) || bytes.Count(body, []byte("There is room to go on.")) != 1 || !bytes.Contains(body, []byte("Carry on, mark them done, or stop if the person asked you to; use ask if you need an answer.")) || bytes.Contains(body, []byte("answer taken from the model")) {
						t.Error("the next request must have the reminder without a promoted answer")
					}
				}
				if strings.HasSuffix(tc.name, "tool") && turn == 2 {
					body, _ := io.ReadAll(r.Body)
					if !bytes.Contains(body, []byte("Tasks still open")) || !bytes.Contains(body, []byte("[harness note]")) {
						t.Error("the next request did not include the framed reminder")
					}
					args := `{"action":"read"}`
					switch tc.name {
					case "cleared by tool":
						args = `{"action":"write","items":[]}`
					case "changed by a tool":
						args = `{"action":"write","items":[{"text":"Follow-up task","status":"pending"}]}`
					}
					call := map[string]any{"index": 0, "id": "todo", "type": "function",
						"function": map[string]any{"name": "todo", "arguments": args}}
					writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{
						"delta": map[string]any{"tool_calls": []any{call}}, "finish_reason": "tool_calls",
					}}})
					return
				}
				if tc.name == "changed without calls" && turn <= 4 {
					chat.SetTaskItems([]events.TaskItem{{Text: fmt.Sprint("task ", turn), Status: "pending"}})
				}
				streamReply(t, w, "Work report.")
			}))
			defer model.Close()
			runner, item, _, cfg := fallbackConnectionFixture(t, model.URL, "", "", 32768)
			chat = item
			cfg.Approval.Mode = config.ApprovalModeBoundaryOnly
			runner.tools = tools.New(tools.NewTodo())
			chat.ToolsEnabled["todo"] = true
			chat.Append(events.Message{ID: "start", Role: "user", Content: "go", Category: "history"})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			reason, detail, _ := runner.Run(ctx, chat, "run")
			nudges := 0
			lastAnswer := ""
			for _, message := range chat.MessagesCopy() {
				if message.Role == "assistant" && len(message.ToolCalls) == 0 {
					lastAnswer = message.Content
				}
				if message.Category == "task_nudge" {
					nudges++
					if !strings.HasPrefix(message.Content, "Tasks still open: ") || strings.Count(message.Content, "There is room to go on.") != 1 || (emptyFirst && strings.ContainsAny(message.Content, "0123456789")) {
						t.Errorf("unexpected reminder wording %q", message.Content)
					}
					if message.Role != "harness" || strings.Contains(message.Content, "First task") != emptyFirst {
						t.Fatalf("unexpected reminder: %+v", message)
					}
				}
			}
			if reason != tc.reason || !strings.Contains(detail, tc.detail) || int(requests.Load()) != tc.requests || nudges != tc.reminders {
				t.Fatalf("stop=%s detail=%q requests=%d reminders=%d", reason, detail, requests.Load(), nudges)
			}
			if reason == "done" && lastAnswer != "Work report." {
				t.Fatalf("final answer was not retained: %q", lastAnswer)
			}
			if tc.name == "unchanged after a tool" && !strings.Contains(fmt.Sprint(chat.TaskItems()), "Second task") {
				t.Fatal("the task list changed on completion")
			}
		})
	}
}

// A question asked with tasks left from an earlier run is answered and the run ends: the
// reminder covers only tasks this run made or changed (item 3c9, chat s18's 11:28 turn).
func TestCarriedOverTasksAreNotReminded3c9(t *testing.T) {
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		streamReply(t, w, "Two issues: the retire call answers 412, and the listing pages twice.")
	}))
	defer model.Close()
	runner, chat, _, cfg := fallbackConnectionFixture(t, model.URL, "", "", 32768)
	cfg.Approval.Mode = config.ApprovalModeBoundaryOnly
	runner.tools = tools.New(tools.NewTodo())
	chat.ToolsEnabled["todo"] = true
	chat.SetTaskItems([]events.TaskItem{{Text: "Retire the remaining devices", Status: "in_progress"}, {Text: "Investigate two devices", Status: "pending"}})
	chat.Append(events.Message{ID: "ask", Role: "user", Content: "tell me what issues you encountered", Category: "history"})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reason, _, _ := runner.Run(ctx, chat, "run")
	for _, message := range chat.MessagesCopy() {
		if message.Category == "task_nudge" || len(message.ToolCalls) > 0 {
			t.Fatalf("carried-over tasks led the run on: %+v", message)
		}
	}
	if reason != "done" || requests.Load() != 1 || len(chat.TaskItems()) != 2 {
		t.Fatalf("stop=%s requests=%d tasks=%d", reason, requests.Load(), len(chat.TaskItems()))
	}
}

func fallbackConnectionFixture(t *testing.T, mainURL, fallbackURL, fallbackID string, fallbackWindow int) (*Runner, *session.Session, *capturedBus, *config.Config) {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Context.Accounting = "estimated"
	main := cfg.Connections[0]
	main.ID, main.Label, main.BaseURL, main.Model, main.Fallback = "main", "Main", mainURL, "main-model", fallbackID
	main.Context.NCtx, main.Context.ReserveOutput = 32768, 4096
	main.Capabilities.Streaming, main.Capabilities.ToolCalls = true, true
	fallback := main
	fallback.ID, fallback.Label, fallback.BaseURL, fallback.Model, fallback.Fallback = "backup", "Backup", fallbackURL, "backup-model", ""
	fallback.Context.NCtx, fallback.Context.ReserveOutput = fallbackWindow, min(4096, fallbackWindow/2)
	cfg.Connections = []config.Connection{main, fallback}
	bus := newCapturedBus()
	lookup := func(id string) (*config.Connection, bool) {
		for i := range cfg.Connections {
			if cfg.Connections[i].ID == id {
				return &cfg.Connections[i], true
			}
		}
		return nil, false
	}
	runner := NewRunner(bus.Bus, tools.New(), &PromptRenderer{text: "system"}, lookup, func() config.Config { return cfg })
	runner.modelRetryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	item := &session.Session{ID: "main", ConnectionID: main.ID, Workspace: root, Runnable: true, ToolsEnabled: map[string]bool{}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	return runner, item, bus, &cfg
}

func streamReply(t *testing.T, w http.ResponseWriter, text string) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": text}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 2}})
}

func TestUnreachableChosenModelDoesNotSwitch3au(t *testing.T) {
	var mainUp atomic.Bool
	var mainCalls, backupCalls atomic.Int32
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mainCalls.Add(1)
		if !mainUp.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		streamReply(t, w, "main answer")
	}))
	defer main.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		backupCalls.Add(1)
		streamReply(t, w, "backup answer")
	}))
	defer backup.Close()
	runner, item, bus, _ := fallbackConnectionFixture(t, main.URL, backup.URL, "backup", 32768)
	item.Append(events.Message{ID: "u1", Role: "user", Content: "first", Category: "history"})
	if reason, detail, _ := runner.Run(context.Background(), item, "r1"); reason == "done" || detail == "" {
		t.Fatalf("unreachable run=(%q,%q)", reason, detail)
	}
	if mainCalls.Load() != 4 || backupCalls.Load() != 0 {
		t.Fatalf("calls main=%d backup=%d", mainCalls.Load(), backupCalls.Load())
	}
	for _, event := range bus.Recent(item.ID) {
		if event.Type == events.SessionUpdated && strings.Contains(fmt.Sprint(event.Data), "continuing on") {
			t.Fatalf("unexpected fallback notice: %#v", event.Data)
		}
	}
	mainUp.Store(true)
	item.Append(events.Message{ID: "u2", Role: "user", Content: "second", Category: "history"})
	if reason, detail, _ := runner.Run(context.Background(), item, "r2"); reason != "done" || detail != "" {
		t.Fatalf("next run=(%q,%q)", reason, detail)
	}
	if mainCalls.Load() != 5 || backupCalls.Load() != 0 {
		t.Fatalf("next message calls main=%d backup=%d", mainCalls.Load(), backupCalls.Load())
	}
}

func TestUnavailableModelDoesNotContactSmallerAlternate3au(t *testing.T) {
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "unavailable", http.StatusBadGateway) }))
	defer main.Close()
	var backupCalls atomic.Int32
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { backupCalls.Add(1); streamReply(t, w, "wrong") }))
	defer backup.Close()
	runner, item, _, _ := fallbackConnectionFixture(t, main.URL, backup.URL, "backup", 64)
	item.Append(events.Message{ID: "u1", Role: "user", Content: strings.Repeat("large request ", 200), Category: "history"})
	reason, detail, _ := runner.Run(context.Background(), item, "r1")
	if reason == "done" || detail == "" {
		t.Fatalf("run=(%q,%q)", reason, detail)
	}
	if backupCalls.Load() != 0 {
		t.Fatalf("oversize fallback was contacted %d times", backupCalls.Load())
	}
}

func TestClientErrorAndNoneDoNotSwitch2ro(t *testing.T) {
	for _, test := range []struct {
		name, fallback string
		status         int
	}{
		{name: "400", fallback: "backup", status: http.StatusBadRequest},
		{name: "none", fallback: "", status: http.StatusServiceUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			var bodies [][]byte
			main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				bodies = append(bodies, body)
				http.Error(w, "fixture", test.status)
			}))
			defer main.Close()
			var backupCalls atomic.Int32
			backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { backupCalls.Add(1); streamReply(t, w, "wrong") }))
			defer backup.Close()
			runner, item, bus, _ := fallbackConnectionFixture(t, main.URL, backup.URL, test.fallback, 32768)
			item.Append(events.Message{ID: "u1", Role: "user", Content: "hello", Category: "history"})
			reason, _, _ := runner.Run(context.Background(), item, "r1")
			if reason != "model_error" || backupCalls.Load() != 0 {
				t.Fatalf("reason=%q backup_calls=%d", reason, backupCalls.Load())
			}
			if test.name == "none" && (len(bodies) != 4 || !bytes.Equal(bodies[0], bodies[3])) {
				t.Fatalf("none changed ordinary retry bytes: requests=%d", len(bodies))
			}
			for _, event := range bus.Recent(item.ID) {
				if event.Type == events.SessionUpdated && strings.Contains(fmt.Sprint(event.Data), "continuing on") {
					t.Fatalf("unexpected fallback notice: %#v", event.Data)
				}
			}
		})
	}
}

// item 38g: a model server's 500 uses the attempts left; a 4xx and a 500 saying the prompt does
// not fit end the run on the first answer; a 500 that outlasts the attempts names the server.
func runAgainstStandIn(t *testing.T, answer func(call int32, w http.ResponseWriter)) (string, string, int32, []events.Event) {
	t.Helper()
	var calls atomic.Int32
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { answer(calls.Add(1), w) }))
	defer main.Close()
	runner, item, bus, _ := fallbackConnectionFixture(t, main.URL, main.URL, "", 32768)
	item.Append(events.Message{ID: "u1", Role: "user", Content: "hello", Category: "history"})
	reason, detail, _ := runner.Run(context.Background(), item, "r1")
	return reason, detail, calls.Load(), bus.Recent(item.ID)
}

func TestA500IsTriedAgainAndTheRunContinues38g(t *testing.T) {
	reason, _, calls, recent := runAgainstStandIn(t, func(call int32, w http.ResponseWriter) {
		if call == 1 {
			http.Error(w, "500 Internal Server Error\n\nServer got itself in trouble", http.StatusInternalServerError)
			return
		}
		streamReply(t, w, "answered")
	})
	if reason != "done" || calls != 2 {
		t.Fatalf("reason=%q calls=%d", reason, calls)
	}
	retried := false
	for _, event := range recent {
		data, _ := event.Data.(map[string]any)
		if event.Type == events.ModelRetry && data["status"] == 500 && data["attempt"] == 2 && data["class"] != "" {
			retried = true
		}
	}
	if !retried {
		t.Fatal("the journal has no retry naming the 500")
	}
}

func TestA400AndADoesNotFit500EndOnTheFirstAnswer38g(t *testing.T) {
	for _, answer := range []struct {
		status int
		body   string
	}{{http.StatusBadRequest, "bad request"}, {http.StatusInternalServerError, "prompt is too long for this model"}} {
		reason, _, calls, _ := runAgainstStandIn(t, func(_ int32, w http.ResponseWriter) { http.Error(w, answer.body, answer.status) })
		if reason != "model_error" || calls != 1 {
			t.Fatalf("%d %q: reason=%q calls=%d", answer.status, answer.body, reason, calls)
		}
	}
}

func TestA500ThatOutlastsTheAttemptsNamesServerTokensAndAttempts38g(t *testing.T) {
	reason, detail, calls, _ := runAgainstStandIn(t, func(_ int32, w http.ResponseWriter) {
		http.Error(w, "Server got itself in trouble", http.StatusInternalServerError)
	})
	if reason != "model_error" || calls != 4 {
		t.Fatalf("reason=%q calls=%d", reason, calls)
	}
	if !regexp.MustCompile(`^Main \(main-model\) answered HTTP 500 after 4 attempts · sent about \d+ prompt tokens to a 32768-token window\n`).MatchString(detail) ||
		!strings.Contains(detail, "Server got itself in trouble") {
		t.Fatalf("stop line = %q", detail)
	}
}

func runSingleReply(t *testing.T, delta map[string]any) (string, string, events.Message) {
	return runSingleReplyAtContext(t, delta, 32768)
}

func runSingleReplyAtContext(t *testing.T, delta map[string]any, nctx int) (string, string, events.Message) {
	t.Helper()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
	}))
	defer model.Close()
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Context.Accounting = "estimated"
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
	connection.Context.NCtx, connection.Context.ReserveOutput = nctx, 4096
	connection.Capabilities.NCtx = 32768
	connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = true, true
	cfg.Connections = []config.Connection{connection}
	runner := NewRunner(events.NewBus(), tools.New(), &PromptRenderer{text: "system"}, func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }, func() config.Config { return cfg })
	item := &session.Session{ID: "main", ConnectionID: connection.ID, Workspace: root, Runnable: true, ToolsEnabled: map[string]bool{}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	item.Append(events.Message{ID: "u1", Role: "user", Content: "continue", Category: "history"})
	reason, detail, _ := runner.Run(context.Background(), item, "r1")
	messages := item.MessagesCopy()
	return reason, detail, messages[len(messages)-1]
}

func TestUnknownAndOverstatedContextsStillRunAgainstFixture2qr(t *testing.T) {
	for _, nctx := range []int{0, 32_000_000} {
		reason, detail, reply := runSingleReplyAtContext(t, map[string]any{"content": "ok"}, nctx)
		if reason != "done" || detail != "" || reply.Content != "ok" {
			t.Fatalf("n_ctx=%d reason=%q detail=%q reply=%+v", nctx, reason, detail, reply)
		}
	}
}

func TestReasoningOnlyReplyIsShownAndNamed(t *testing.T) {
	reason, detail, reply := runSingleReply(t, map[string]any{"reasoning_content": "The answer is forty-two."})
	if reason != "reply_empty_reasoning_shown" || detail != "reply empty — reasoning shown" {
		t.Fatalf("run=(%q,%q)", reason, detail)
	}
	if !strings.Contains(reply.Content, "The answer is forty-two.") || !strings.Contains(reply.Content, "answer taken from the model's reasoning") || reply.Reasoning != "The answer is forty-two." {
		t.Fatalf("reply=%+v", reply)
	}
}

func TestAnnouncedWordsDoNotControlRun(t *testing.T) {
	for _, answer := range []string{"I'll start by reading the guide.", "Let me check the fixture."} {
		reason, detail, reply := runSingleReply(t, map[string]any{"content": answer})
		if reason != "done" || detail != "" || reply.Content != answer {
			t.Fatalf("run=(%q,%q) reply=%q", reason, detail, reply.Content)
		}
	}
}
