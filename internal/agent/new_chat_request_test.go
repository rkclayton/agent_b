package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/memory"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestFreshModelRequestContainsOnlyCurrentSavedFacts(t *testing.T) {
	stub := newByteLimitStub(t, 1<<30)
	runner, item, _ := byteLimitRunner(t, stub)
	runner.prompt = &PromptRenderer{text: "system\n{{memory}}"}
	root := t.TempDir()
	cfg := config.Defaults(root)
	saved := memory.New(root, func() config.Config { return cfg }, nil)
	remember := tools.NewRemember(saved, events.NewBus())
	chatA := &session.Session{ID: "facts-first-chat", AgentID: "agent_b", OwnerID: cfg.Agents[0].OwnerID, Workspace: root}
	chatB := &session.Session{ID: "facts-correction-chat", AgentID: "agent_b", OwnerID: cfg.Agents[0].OwnerID, Workspace: root}
	write := func(chat *session.Session, subject, key, value string) {
		t.Helper()
		if _, err := remember.Call(context.Background(), chat, map[string]any{"scope": "user", "subject": subject, "fact": key, "note": value}); err != nil {
			t.Fatal(err)
		}
	}
	write(chatA, "Gateway", "Address", "gateway-before.example.test")
	write(chatA, "Gateway", "Routes", "Supports inventory and status")
	write(chatA, "Preferences", "Reports", "Prefer daily reports")
	write(chatB, "Gateway", "Address", "gateway-after.example.test")
	reopened := memory.New(root, func() config.Config { return cfg }, nil)
	block, _, err := reopened.LoadAgent(context.Background(), "agent_b", item.ConnectionID)
	if err != nil {
		t.Fatal(err)
	}
	item.AgentMemoryBlock = block
	item.Append(events.Message{ID: "u-current", Role: "user", Content: "Check the gateway", Category: "history"})
	if reason, detail, _ := runner.Run(context.Background(), item, "current"); reason != "done" {
		t.Fatalf("run=%s %s", reason, detail)
	}
	for _, expected := range []string{"gateway-after.example.test", "Supports inventory and status", "Prefer daily reports"} {
		if !strings.Contains(stub.last, expected) {
			t.Fatalf("request omitted %q", expected)
		}
	}
	if strings.Contains(stub.last, "gateway-before.example.test") || strings.Contains(stub.last, "agentb-fact") {
		t.Fatal("the first request contained historical or storage data")
	}
}

func TestNewChatFirstRequestContainsExactlyStartupContextAndNewUser(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Context.Accounting = "estimated"
	connection := cfg.Connections[0]
	connection.BaseURL = "http://127.0.0.1:1"
	connection.RequestTimeoutS = 1
	connection.Context.NCtx = 32768
	connection.Context.ReserveOutput = 8192
	connection.Capabilities.Tokenize = false
	connection.Capabilities.Streaming = true
	connection.Capabilities.ToolCalls = true
	connection.Capabilities.OverflowBehavior = "error"
	bus := events.NewBus()
	var request events.Event
	bus.SetSink(func(event events.Event) error {
		if event.Type == events.ModelRequest {
			request = event
		}
		return nil
	})
	toolset := tools.New(&runScriptPolicyTool{})
	runner := NewRunner(bus, toolset, &PromptRenderer{text: "system\nmemory={{memory}}\ntools={{tools}}"}, func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }, func() config.Config { return cfg })
	item := &session.Session{ID: "new-chat", ConnectionID: connection.ID, Workspace: t.TempDir(), Runnable: true, MemoryBlock: "## Folder memory\n- remembered fact", Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"run_script": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}, Budget: events.Budget{NCtx: 32768, Reserve: 8192}}
	if _, err := runner.AddUser(context.Background(), item, "new request"); err != nil {
		t.Fatal(err)
	}
	_, _, _ = runner.Run(context.Background(), item, "r1")
	body, ok := request.Body.(map[string]any)
	if !ok {
		t.Fatalf("1 system prompt: request body missing: %#v", request.Body)
	}
	messages, ok := body["messages"].([]llm.Message)
	if !ok || len(messages) != 2 || messages[0].Role != "system" {
		t.Fatalf("1 system prompt: messages=%#v", messages)
	}
	if toolsBody, ok := body["tools"].([]any); !ok || len(toolsBody) != 1 {
		t.Fatalf("2 tool schemas: tools=%#v", body["tools"])
	}
	if content, ok := messages[0].Content.(string); !ok || !strings.Contains(content, "memory=This folder has 1 saved notes; recall reads them.") || strings.Contains(content, "remembered fact") {
		t.Fatalf("3 memory count: content=%#v", content)
	}
	if messages[1].Role != "user" || messages[1].Content != "new request" {
		t.Fatalf("4 new user message: message=%#v", messages[1])
	}
	if len(messages) != 2 {
		t.Fatalf("5 nothing else: messages=%#v", messages)
	}
}

func TestPromptPrefixRetainsBoundedSamples334(t *testing.T) {
	runner := &Runner{cfg: func() config.Config { return config.Config{} }}
	request := llm.Request{Messages: []llm.Message{{Role: "user", Content: strings.Repeat("x", 2*promptPrefixSample)}}}
	for index := 0; index < 2*len(runner.prefixes); index++ {
		state := &runState{r: runner, s: &session.Session{ID: fmt.Sprint(index)}, connection: &config.Connection{}, request: request,
			requestEvent: events.Event{Data: map[string]any{}}}
		state.recordPromptPrefix()
	}
	total := 0
	for _, prefix := range runner.prefixes {
		total += cap(prefix.sample)
	}
	if total != 1<<20 {
		t.Fatalf("retained sample capacity = %d, want 1 MiB", total)
	}
}

func TestPromptDateAndPrefixFollowTheCurrentRequest334(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "Fixture complete."}, "finish_reason": "stop"}}})
	}))
	defer model.Close()
	cfg := config.Defaults(t.TempDir())
	cfg.Context.Accounting = "estimated"
	connection := cfg.Connections[0]
	connection.BaseURL, connection.Context.NCtx, connection.Capabilities.Streaming = model.URL, 32768, true
	bus := events.NewBus()
	var request events.Event
	bus.SetSink(func(event events.Event) error {
		if event.Type == events.ModelRequest {
			request = event
		}
		return nil
	})
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.Local)
	renderer := &PromptRenderer{text: "Use the fixture workspace.\nCurrent date: {{date}}. Timezone: {{os_context}}.", now: func() time.Time { return now }}
	runner := NewRunner(bus, tools.New(tools.NewTodo()), renderer, func(string) (*config.Connection, bool) { return &connection, true }, func() config.Config { return cfg })
	item := &session.Session{ID: "fixture", ConnectionID: connection.ID, Workspace: t.TempDir(), Runnable: true, CreatedAt: now, ToolsEnabled: map[string]bool{"todo": true}}
	ctx := context.Background()
	run := func(id string) []llm.Message {
		t.Helper()
		if reason, detail, _ := runner.Run(ctx, item, id); reason != "done" {
			t.Fatalf("run %s = %q, %q", id, reason, detail)
		}
		return request.Body.(map[string]any)["messages"].([]llm.Message)
	}
	if _, err := runner.AddUser(ctx, item, "Read the fixture."); err != nil {
		t.Fatal(err)
	}
	addTodo := func(id, args string) {
		item.Append(events.Message{Role: "assistant", Category: "history", ToolCalls: []events.ToolCall{{ID: id, Name: "todo", Arguments: args}}},
			events.Message{Role: "tool", Category: "results", Name: "todo", ToolCallID: id, Content: "task list updated"})
	}
	old := `{"items":[{"text":"fixture task","status":"doing"}]}`
	addTodo("todo-1", old)
	first := run("r1")
	now = now.AddDate(0, 0, 1)
	if _, err := runner.AddUser(ctx, item, "Finish the fixture."); err != nil {
		t.Fatal(err)
	}
	addTodo("todo-2", `{"items":[{"text":"fixture task","status":"done"}]}`)
	second := run("r2")
	if !strings.Contains(first[0].Content.(string), "2026-01-01") ||
		!strings.Contains(second[0].Content.(string), "Current date: 2026-01-02.") ||
		strings.Contains(second[0].Content.(string), "2026-01-01") {
		t.Fatalf("system instructions did not follow the current local date: %q -> %q", first[0].Content, second[0].Content)
	}
	if second[1].Role != "developer" || second[3].ToolCalls[0].Function.Arguments != old ||
		!strings.Contains(second[1].Content.(string), "Recorded local date: 2026-01-01.") ||
		strings.Contains(second[6].Content.(string), "2026-01-02") {
		t.Fatalf("history did not retain its original task and date without repeating today's date: %#v", second)
	}
	if status := request.Data.(map[string]any)["prompt_prefix"]; status != "System text changed" {
		t.Fatalf("prefix status at rollover = %q", status)
	}
	cfg.Shell.TrustedFolders = []config.TrustedFolder{{Path: t.TempDir()}}
	run("r3")
	if status := request.Data.(map[string]any)["prompt_prefix"]; status != "Previous prompt inputs matched" {
		t.Fatalf("same-day prefix status after changing unrelated trusted folders = %q", status)
	}
}
