package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/tools"
)

// v0.70.1 overrule: "Build plan now? → yes" sends the fixed opening request
// as the planning chat's first message, and nothing else; a chat already
// under way is only opened.
// messageReplayFixture is a server with a real scheduler on a model stub that counts
// requests, and a plan registered for a fresh repository.
func messageReplayFixture(t *testing.T, prepare func(repo string)) (*Server, *session.Registry, *agent.Scheduler, *atomic.Int32) {
	t.Helper()
	requests := &atomic.Int32{}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		encoded, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "Reading the repository."}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 5}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", encoded)
	}))
	t.Cleanup(model.Close)
	repo, data := t.TempDir(), t.TempDir()
	prepare(repo)
	cfg := config.Defaults(repo)
	cfg.Context.Accounting = "estimated"
	p := runnableTestConnection("fake")
	p.BaseURL = model.URL
	cfg.Connections = []config.Connection{p}
	cfg.Agents = []config.Agent{{Name: "Build", B: "fake", Toolset: config.FullToolset()}}
	bus := events.NewBus()
	writers, err := events.NewWriters(filepath.Join(data, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writers.Close() })
	server := newTestServer(t, &cfg, filepath.Join(data, "harness.json"), repo, RuntimeRoots{Application: repo, Data: data, Workspace: repo}, bus)
	registry := session.NewRegistry(bus, writers, server.Connection, 0, server.ConfigSnapshot)
	server.SetRegistry(registry)
	promptPath := filepath.Join(data, "system.md")
	if err := os.WriteFile(promptPath, []byte("system"), 0o600); err != nil {
		t.Fatal(err)
	}
	renderer, err := agent.LoadTemplate(promptPath)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(bus, tools.New(), renderer, server.Connection, server.ConfigSnapshot)
	scheduler := agent.NewScheduler(runner, registry, bus, server.ConfigSnapshot)
	server.SetRuntime(scheduler, runner, renderer)
	return server, registry, scheduler, requests
}

func TestMessageReopensAClosedChatInTheSameRequest2rd(t *testing.T) {
	server, registry, scheduler, _ := messageReplayFixture(t, func(string) {})
	send := func(name string, phone bool) {
		item, err := registry.Create(name, "build", "")
		if err != nil {
			t.Fatal(err)
		}
		if err = registry.Close(item.ID); err != nil {
			t.Fatal(err)
		}
		body := `{"session_id":"` + item.ID + `","text":"continue this chat"}`
		if phone {
			answer := dispatch(t, server, `{"v":1,"kind":"request","id":"00112233445566778899aabbccddeeff","route":"message","body":`+body+`}`)
			if answer.Status != http.StatusAccepted {
				t.Fatalf("phone message = %d %s", answer.Status, answer.Body)
			}
		} else {
			answer := httptest.NewRecorder()
			server.message(answer, httptest.NewRequest(http.MethodPost, "/api/message", strings.NewReader(body)))
			if answer.Code != http.StatusAccepted {
				t.Fatalf("page message = %d %s", answer.Code, answer.Body.String())
			}
		}
		if item.IsClosed() {
			t.Fatal("the accepted message left the chat closed")
		}
		for deadline := time.Now().Add(5 * time.Second); scheduler.Active(item.ID) && time.Now().Before(deadline); {
			time.Sleep(10 * time.Millisecond)
		}
		messages := item.MessagesCopy()
		if len(messages) == 0 || messages[0].Content != "continue this chat" {
			t.Fatalf("message was not accepted in the reopened chat: %+v", messages)
		}
	}
	send("page closed", false)
	send("phone closed", true)
	missing := httptest.NewRecorder()
	server.message(missing, httptest.NewRequest(http.MethodPost, "/api/message", strings.NewReader(`{"session_id":"missing","text":"continue"}`)))
	if missing.Code != http.StatusBadRequest || !strings.Contains(missing.Body.String(), "session not found") {
		t.Fatalf("unreopenable chat = %d %s", missing.Code, missing.Body.String())
	}
}

func TestWithdrawQueuedMessagePersistsWhileModelIsUnreachable338(t *testing.T) {
	server, registry, scheduler, calls := messageReplayFixture(t, func(string) {})
	eventsFile, err := os.Create(filepath.Join(t.TempDir(), "withdrawal.events"))
	if err != nil {
		t.Fatal(err)
	}
	defer eventsFile.Close()
	encoder := json.NewEncoder(eventsFile)
	server.bus.SetSink(func(event events.Event) error { return encoder.Encode(event) })
	item, err := registry.Create("withdrawal", "build", "")
	if err != nil {
		t.Fatal(err)
	}
	scheduler.HoldModel(item.ID)
	for _, text := range []string{"keep queued", "return this draft"} {
		if result, err := scheduler.Submit(context.Background(), item.ID, text); err != nil || !result.Queued {
			t.Fatalf("queue: %+v, %v", result, err)
		}
	}
	messageID := item.MessagesCopy()[1].ID
	body := fmt.Sprintf(`{"session_id":%q,"message_id":%q}`, item.ID, messageID)
	request := httptest.NewRequest(http.MethodPost, "/api/message/withdraw", strings.NewReader(body))
	request.Header.Set("X-AgentB-Mutation-Token", server.mutationToken)
	request.AddCookie(&http.Cookie{Name: browserSessionCookie, Value: server.browserSession})
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "return this draft") {
		t.Fatalf("withdrawal: %d %s", response.Code, response.Body.String())
	}
	reopened, err := projection.ProjectFileState(eventsFile.Name(), 0)
	if err != nil {
		t.Fatal(err)
	}
	var users []string
	withdrawn := false
	for _, entry := range reopened.Chat {
		if entry.Type == "user" {
			users = append(users, entry.Text)
		}
	}
	for _, entry := range reopened.Timeline {
		if data, ok := entry.Data.(map[string]any); entry.Type == events.MessageRemoved && ok {
			withdrawn = data["id"] == messageID && data["reason"] == "queued_withdrawn" && len(data) == 2
		}
	}
	if len(users) != 1 || users[0] != "keep queued" || reopened.QueuedMessages != 1 || item.Snapshot().Run.QueuePosition != 1 || calls.Load() != 0 || !withdrawn {
		t.Fatalf("reopened: users=%v queued=%d model requests=%d withdrawal=%t", users, reopened.QueuedMessages, calls.Load(), withdrawn)
	}
}

// Item 30q: the model is called only when a run asks. Ten finished runs of every size
// (one call, tool calls, a wall-clock limit, a model error) and an idle stretch: the
// stand-in sees exactly the runs' own requests and none more. Chat naming is a separate
// call (chat_first_name.go) and is kept out by a name the user set. Red first: with the
// pass started as the launch started it, the wall-clock run drew one request more.
func TestOnlyRunsCallTheModel30q(t *testing.T) {
	var requests atomic.Int32
	stream := func(w http.ResponseWriter, delta map[string]any, finish string) {
		encoded, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": finish}}, "usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 5}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", encoded)
	}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		want, results := 0, 0
		text := ""
		for _, message := range body.Messages {
			if message.Role == "tool" {
				results++
			}
			if content, ok := message.Content.(string); ok && message.Role == "user" {
				text = content
			}
		}
		fmt.Sscanf(text, "tools %d", &want)
		switch {
		case strings.HasPrefix(text, "fail"):
			http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
		case strings.HasPrefix(text, "slow"):
			time.Sleep(1500 * time.Millisecond)
			stream(w, map[string]any{"content": "late"}, "stop")
		case results < want:
			arguments := fmt.Sprintf(`{"path":"f%d.txt"}`, results+1)
			stream(w, map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("c%d", results+1), "type": "function", "function": map[string]any{"name": "read_file", "arguments": arguments}}}}, "tool_calls")
		default:
			stream(w, map[string]any{"content": "Done."}, "stop")
		}
	}))
	t.Cleanup(model.Close)
	server, registry, scheduler, _ := messageReplayFixture(t, func(repo string) {
		for index := 1; index <= 3; index++ {
			if err := os.WriteFile(filepath.Join(repo, fmt.Sprintf("f%d.txt", index)), []byte(fmt.Sprintf("file %d", index)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	})
	server.mu.Lock()
	server.cfg.Connections[0].BaseURL, server.cfg.Run.MaxWallClockSeconds = model.URL, 1
	server.mu.Unlock()
	runs := []struct {
		text string
		own  int32
	}{
		{"short one", 1}, {"short two", 1}, {"short three", 1},
		{"tools 1 a", 2}, {"tools 1 b", 2}, {"tools 2 a", 3}, {"tools 2 b", 3}, {"tools 3", 4},
		{"slow, ended by the wall clock", 1}, {"fail with a model error", 1},
	}
	own := int32(0)
	for _, run := range runs {
		item, err := registry.Create("count", "build", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Rename(item.ID, "named by the user"); err != nil {
			t.Fatal(err)
		}
		if _, err := scheduler.Submit(context.Background(), item.ID, run.text); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		for deadline := time.Now().Add(10 * time.Second); scheduler.Active(item.ID) && time.Now().Before(deadline); {
			time.Sleep(10 * time.Millisecond)
		}
		if scheduler.Active(item.ID) {
			t.Fatalf("run %q did not finish", run.text)
		}
		own += run.own
		// What a finished run leaves behind: anything that arrives now no run asked for.
		time.Sleep(400 * time.Millisecond)
		if got := requests.Load(); got != own {
			t.Fatalf("after %q the model had %d requests; the runs made %d", run.text, got, own)
		}
	}
	time.Sleep(time.Second)
	if got := requests.Load(); got != own {
		t.Fatalf("after an idle stretch the model had %d requests; the runs made %d", got, own)
	}
}
