package agent

import (
	"bytes"
	"context"
	"encoding/json"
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

func TestOpenTasksContinueAndBoundNoProgress3af(t *testing.T) {
	for _, tc := range []struct {
		name, reason, detail string
		requests, reminders  int
	}{
		{"cleared by tool", "done", "", 3, 1},
		{"unchanged", "tasks_stuck", "two reminders", 2, 2},
		{"changed without calls", "tasks_stuck", "three reminders", 3, 3},
		{"empty", "done", "", 1, 0},
		{"open tasks after empty reply", "tasks_stuck", "two reminders", 2, 2},
		{"open tasks after reasoning only", "tasks_stuck", "two reminders", 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			emptyFirst := strings.HasPrefix(tc.name, "open tasks after")
			var chat *session.Session
			var requests atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				turn := requests.Add(1)
				if emptyFirst && turn == 1 {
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
					if !bytes.Contains(body, []byte("2 tasks still open")) || bytes.Contains(body, []byte("answer taken from the model")) {
						t.Error("the next request must have the reminder without a promoted answer")
					}
				}
				if tc.name == "cleared by tool" && turn == 2 {
					body, _ := io.ReadAll(r.Body)
					if !bytes.Contains(body, []byte("tasks still open")) || !bytes.Contains(body, []byte("[harness note]")) {
						t.Error("the next request did not include the framed reminder")
					}
					call := map[string]any{"index": 0, "id": "clear", "type": "function",
						"function": map[string]any{"name": "todo", "arguments": `{"action":"write","items":[]}`}}
					writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{
						"delta": map[string]any{"tool_calls": []any{call}}, "finish_reason": "tool_calls",
					}}})
					return
				}
				if tc.name == "changed without calls" {
					chat.SetTaskItems([]events.TaskItem{{Text: fmt.Sprint("task ", turn), Status: "pending"}})
				}
				streamReply(t, w, "Work report.")
			}))
			defer model.Close()
			runner, item, _, cfg := fallbackConnectionFixture(t, model.URL, "", "", 32768)
			chat = item
			cfg.Approval.Mode = config.ApprovalModeOff
			runner.tools = tools.New(tools.NewTodo())
			chat.ToolsEnabled["todo"] = true
			if emptyFirst {
				chat.SetTaskItems([]events.TaskItem{{Text: "First task", Status: "pending"}, {Text: "Second task", Status: "pending"}})
			} else if tc.name != "empty" {
				chat.SetTaskItems([]events.TaskItem{{Text: "First task", Status: "done"}, {Text: "Second task", Status: "pending"}})
			}
			chat.Append(events.Message{ID: "start", Role: "user", Content: "go", Category: "history"})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			reason, detail, _ := runner.Run(ctx, chat, "run")
			nudges := 0
			for _, message := range chat.MessagesCopy() {
				if message.Category == "task_nudge" {
					nudges++
					if message.Role != "harness" || strings.Contains(message.Content, "First task") != emptyFirst {
						t.Fatalf("unexpected reminder: %+v", message)
					}
				}
			}
			if reason != tc.reason || !strings.Contains(detail, tc.detail) || int(requests.Load()) != tc.requests || nudges != tc.reminders {
				t.Fatalf("stop=%s detail=%q requests=%d reminders=%d", reason, detail, requests.Load(), nudges)
			}
		})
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

func TestUnreachableMainFallsBackWithNoticeAndNextMessageReturnsToMain2ro(t *testing.T) {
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
	if reason, detail, _ := runner.Run(context.Background(), item, "r1"); reason != "done" || detail != "" {
		t.Fatalf("fallback run=(%q,%q)", reason, detail)
	}
	if mainCalls.Load() != 4 || backupCalls.Load() != 1 {
		t.Fatalf("calls main=%d backup=%d", mainCalls.Load(), backupCalls.Load())
	}
	notice := "Main did not answer — continuing on Backup"
	found := false
	for _, event := range bus.Recent(item.ID) {
		if event.Type == events.SessionUpdated {
			data, _ := event.Data.(map[string]any)
			found = found || data["notice"] == notice
		}
	}
	if !found {
		t.Fatalf("notice %q was not journalled", notice)
	}
	mainUp.Store(true)
	item.Append(events.Message{ID: "u2", Role: "user", Content: "second", Category: "history"})
	if reason, detail, _ := runner.Run(context.Background(), item, "r2"); reason != "done" || detail != "" {
		t.Fatalf("next run=(%q,%q)", reason, detail)
	}
	if mainCalls.Load() != 5 || backupCalls.Load() != 1 {
		t.Fatalf("next message calls main=%d backup=%d", mainCalls.Load(), backupCalls.Load())
	}
}

func TestFallbackThatCannotFitNamesBothConnectionsAndSizes2ro(t *testing.T) {
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "unavailable", http.StatusBadGateway) }))
	defer main.Close()
	var backupCalls atomic.Int32
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { backupCalls.Add(1); streamReply(t, w, "wrong") }))
	defer backup.Close()
	runner, item, _, _ := fallbackConnectionFixture(t, main.URL, backup.URL, "backup", 64)
	item.Append(events.Message{ID: "u1", Role: "user", Content: strings.Repeat("large request ", 200), Category: "history"})
	reason, detail, _ := runner.Run(context.Background(), item, "r1")
	if reason != "context_exhausted" || !strings.Contains(detail, "Main (32768 tokens)") || !strings.Contains(detail, "Backup (64 tokens)") || !strings.Contains(detail, "request") {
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

func TestAnnouncedActionContinuesOnceAndAWorkingTurnResetsIt2vt(t *testing.T) {
	announce := map[string]any{"content": "I'll start by reading the skill-authoring guide."}
	call := map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "list", "type": "function", "function": map[string]any{"name": "list_dir", "arguments": `{"path":"."}`}}}}
	for _, test := range []struct {
		name, want string
		replies    []map[string]any
		continues  int
	}{
		{"once", "done", []map[string]any{announce, {"content": "done"}}, 1},
		{"twice", "announced_action_and_stopped", []map[string]any{announce, announce}, 1},
		{"tool resets", "done", []map[string]any{announce, call, announce, {"content": "done"}}, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			continued := 0
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Messages []struct{ Role, Content string } `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Fatal(err)
				}
				for _, message := range request.Messages {
					if message.Role == "developer" && message.Content == "[harness note]\nContinue from the recorded context." {
						continued++
					}
				}
				index := int(calls.Add(1)) - 1
				finish := "stop"
				if _, ok := test.replies[index]["tool_calls"]; ok {
					finish = "tool_calls"
				}
				writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": test.replies[index], "finish_reason": finish}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
			}))
			defer model.Close()
			root := t.TempDir()
			cfg := config.Defaults(root)
			cfg.Context.Accounting = "estimated"
			connection := cfg.Connections[0]
			connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
			connection.Capabilities.NCtx, connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = 32768, true, true
			cfg.Connections = []config.Connection{connection}
			runner := NewRunner(events.NewBus(), tools.New(), &PromptRenderer{text: "system"}, func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }, func() config.Config { return cfg })
			item := &session.Session{ID: "main", ConnectionID: "main", Workspace: root, Runnable: true, ToolsEnabled: map[string]bool{"list_dir": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
			item.Append(events.Message{ID: "u1", Role: "user", Content: "work", Category: "history"})
			reason, _, _ := runner.Run(context.Background(), item, "r1")
			if reason != test.want || int(calls.Load()) != len(test.replies) || continued != test.continues {
				t.Fatalf("reason=%q calls=%d continues=%d", reason, calls.Load(), continued)
			}
		})
	}
}
