package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestModelLoadingWatchUsesThePublishedStatusAndStopsWithTheAnswer2rw(t *testing.T) {
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		status := "loading"
		if requests.Add(1) > 1 {
			status = "loaded"
		}
		fmt.Fprintf(w, `{"data":[{"id":"chosen","status":{"value":%q}}]}`, status)
	}))
	defer model.Close()
	ctx, cancel := context.WithCancel(context.Background())
	reports := make(chan bool, 3)
	started := time.Now()
	go watchConnectionModelLoading(ctx, llm.New(&config.Connection{BaseURL: model.URL, RequestTimeoutS: 1}), &config.Connection{Model: "chosen", Capabilities: config.Capabilities{Server: "llama.cpp"}}, 20*time.Millisecond, func(load modelLoad) { reports <- load.State == "loading" })
	if !<-reports || <-reports {
		t.Fatal("loading did not move to loaded")
	}
	if time.Since(started) < 20*time.Millisecond {
		t.Fatal("status questions were not spaced")
	}
	cancel()
	count := requests.Load()
	time.Sleep(30 * time.Millisecond)
	if requests.Load() != count {
		t.Fatal("status question followed the first answer byte")
	}
	watchConnectionModelLoading(context.Background(), llm.New(&config.Connection{BaseURL: model.URL}), &config.Connection{Capabilities: config.Capabilities{Server: "ollama"}}, time.Millisecond, func(modelLoad) {})
	if requests.Load() != count {
		t.Fatal("a server without loading status was questioned")
	}
}

// item 38f: each server kind with a loading signal shows loading, then loaded, in order, whatever
// server kind the connection recorded.
func watchStandIn(t *testing.T, recorded string, answer func(path string, call int) (int, string)) []modelLoad {
	t.Helper()
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		status, body := answer(request.URL.Path, int(calls.Add(1)))
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	defer model.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	var seen []modelLoad
	var last modelLoad
	connection := &config.Connection{BaseURL: model.URL, Model: "chosen", RequestTimeoutS: 1, Capabilities: config.Capabilities{Server: recorded}}
	watchConnectionModelLoading(ctx, llm.New(connection), connection, 20*time.Millisecond, func(load modelLoad) {
		if load != last {
			seen = append(seen, load)
			last = load
		}
	})
	return seen
}

func loadStates(seen []modelLoad) string {
	states := []string{}
	for _, load := range seen {
		states = append(states, load.Signal+":"+load.State)
	}
	return strings.Join(states, " ")
}

func TestARouterShowsLoadingThenLoaded38f(t *testing.T) {
	seen := watchStandIn(t, "", func(path string, call int) (int, string) {
		if path != "/v1/models" {
			return 404, ""
		}
		if call < 4 {
			return 200, `{"data":[{"id":"other","status":{"value":"loaded"}},{"id":"chosen","status":{"value":"loading"}}]}`
		}
		return 200, `{"data":[{"id":"chosen","status":{"value":"loaded"}}]}`
	})
	if got := loadStates(seen); got != "models_status:loading models_status:loaded" {
		t.Fatalf("router states = %q", got)
	}
}

func TestLlamaSwapShowsLoadingThenLoaded38f(t *testing.T) {
	seen := watchStandIn(t, "openai-compatible", func(path string, call int) (int, string) {
		switch {
		case path == "/v1/models":
			return 200, `{"data":[{"id":"chosen"}]}`
		case path == "/running" && call < 6:
			return 200, `{"running":[{"model":"chosen","state":"starting"}]}`
		case path == "/running":
			return 200, `{"running":[{"model":"chosen","state":"ready"}]}`
		}
		return 404, ""
	})
	if got := loadStates(seen); got != "running:loading running:loaded" {
		t.Fatalf("llama-swap states = %q", got)
	}
}

func TestASingleLlamaServerShowsLoadingThenLoaded38f(t *testing.T) {
	seen := watchStandIn(t, "llama.cpp", func(path string, call int) (int, string) {
		switch {
		case path == "/health" && call < 8:
			return 503, `{"error":{"code":503,"message":"Loading model","type":"unavailable_error"}}`
		case path == "/health":
			return 200, `{"status":"ok"}`
		case path == "/v1/models" && call < 8:
			return 503, `{"error":{"code":503,"message":"Loading model","type":"unavailable_error"}}`
		case path == "/v1/models":
			return 200, `{"data":[{"id":"chosen"}]}`
		}
		return 404, ""
	})
	if got := loadStates(seen); got != "health:loading health:loaded" {
		t.Fatalf("single llama-server states = %q", got)
	}
}

func TestAServerWithNoLoadingSignalKeepsWaiting38f(t *testing.T) {
	seen := watchStandIn(t, "openai-compatible", func(path string, _ int) (int, string) {
		if path == "/v1/models" {
			return 200, `{"data":[{"id":"chosen"}]}`
		}
		if path == "/health" {
			return 200, `{"status":"ok"}`
		}
		return 404, ""
	})
	if got := loadStates(seen); got != ":no_signal" {
		t.Fatalf("a server with no loading signal reported %q", got)
	}
}

func TestRunStartRepairsScratchAndRefusesMissingRepositoryBeforeModel(t *testing.T) {
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 1}})
	}))
	defer model.Close()

	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Context.Accounting = "estimated"
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
	connection.Context.NCtx, connection.Context.ReserveOutput = 32768, 8192
	connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = true, true
	cfg.Connections = []config.Connection{connection}
	lookup := func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }
	runner := NewRunner(newCapturedBus().Bus, tools.New(), &PromptRenderer{text: "system"}, lookup, func() config.Config { return cfg })

	scratch := filepath.Join(root, "scratch", "s1")
	scratchChat := &session.Session{ID: "s1", ConnectionID: "main", Workspace: scratch, WorkspaceMissing: true, Scratch: true, Runnable: false, NotRunnableReason: "scratch folder is unavailable", ToolsEnabled: map[string]bool{}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	if reason, detail, _ := runner.Run(context.Background(), scratchChat, "r1"); reason != "done" || detail != "" {
		t.Fatalf("scratch run=(%q,%q)", reason, detail)
	}
	if info, err := os.Stat(scratch); err != nil || !info.IsDir() {
		t.Fatalf("scratch was not recreated: %v", err)
	}
	if got := scratchChat.Snapshot(); got.WorkspaceMissing || !got.Runnable || got.NotRunnableReason != "" {
		t.Fatalf("scratch state was not repaired: %+v", got)
	}

	repo := filepath.Join(root, "deleted-repo")
	repoChat := &session.Session{ID: "s2", ConnectionID: "main", Workspace: repo, Runnable: true, ToolsEnabled: map[string]bool{}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	before := requests.Load()
	reason, detail, turns := runner.Run(context.Background(), repoChat, "r2")
	if reason != "workspace_not_runnable" || !strings.Contains(detail, repo) || turns != 0 || requests.Load() != before {
		t.Fatalf("repo run=(%q,%q,%d) requests=%d->%d", reason, detail, turns, before, requests.Load())
	}
	if got := repoChat.Snapshot(); !got.WorkspaceMissing || got.Runnable || !strings.Contains(got.NotRunnableReason, repo) {
		t.Fatalf("repo snapshot=%+v", got)
	}
}

func TestNearOutputFloorCompactsBeforeGeneration(t *testing.T) {
	var maxTokens atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, request)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		maxTokens.Store(int32(body["max_tokens"].(float64)))
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 1000, "completion_tokens": 1}})
	}))
	defer model.Close()

	cfg := config.Defaults(t.TempDir())
	cfg.Context.Accounting = "estimated"
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
	connection.Context.NCtx, connection.Context.ReserveOutput = 12500, 4096
	connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = true, true
	cfg.Connections = []config.Connection{connection}
	lookup := func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }
	bus := newCapturedBus()
	runner := NewRunner(bus.Bus, tools.New(), &PromptRenderer{text: "system"}, lookup, func() config.Config { return cfg })
	item := &session.Session{ID: "main", ConnectionID: "main", Workspace: t.TempDir(), Runnable: true, ToolsEnabled: map[string]bool{}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	for index := 0; index < 8; index++ {
		callID := fmt.Sprintf("call-old-%d", index)
		item.Append(events.Message{ID: fmt.Sprintf("a-old-%d", index), Role: "assistant", Category: "history", Turn: index + 1, ToolCalls: []events.ToolCall{{ID: callID, Name: "read_file", Arguments: fmt.Sprintf(`{"path":"old-%d.txt"}`, index)}}})
		item.Append(events.Message{ID: fmt.Sprintf("t-old-%d", index), Role: "tool", Name: "read_file", ToolCallID: callID, Category: "files", Content: strings.Repeat("old output ", 600), Turn: index + 1})
	}
	item.Append(events.Message{ID: "u-new", Role: "user", Category: "history", Content: "continue", Turn: 0})

	reason, detail, _ := runner.Run(context.Background(), item, "r1")
	if reason != "done" || detail != "" {
		t.Fatalf("run=(%q,%q)", reason, detail)
	}
	if got := int(maxTokens.Load()); got < minimumOutputFloor {
		t.Fatalf("generation max_tokens=%d, floor=%d", got, minimumOutputFloor)
	}
	compactionIndex, requestIndex := -1, -1
	for index, event := range bus.Recent(item.ID) {
		if event.Type == events.Compaction && compactionIndex < 0 {
			compactionIndex = index
		}
		if event.Type == events.ModelRequest && requestIndex < 0 {
			requestIndex = index
		}
	}
	if compactionIndex < 0 || requestIndex < 0 || compactionIndex > requestIndex {
		t.Fatalf("compaction index=%d request index=%d", compactionIndex, requestIndex)
	}
}

func TestTruncatedToolStopsAndNeverWritesHarnessUserJSONL(t *testing.T) {
	var streamCalls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, request)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if stream, _ := body["stream"].(bool); !stream {
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "Retry test"}, "finish_reason": "stop"}}})
			return
		}
		switch streamCalls.Add(1) {
		case 1:
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "cut", "type": "function", "function": map[string]any{"name": "write_file", "arguments": `{"path":"x.txt","content":"cut`}}}}, "finish_reason": "length"}}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 4096}})
		default:
			t.Error("a truncated tool call triggered another request")
		}
	}))
	defer model.Close()

	root := t.TempDir()
	writers, err := events.NewWriters(root)
	if err != nil {
		t.Fatal(err)
	}
	logPath, err := writers.OpenSession("main")
	if err != nil {
		t.Fatal(err)
	}
	bus := newCapturedBus()
	bus.SetSink(func(event events.Event) error {
		bus.mu.Lock()
		bus.values = append(bus.values, event)
		bus.mu.Unlock()
		return writers.Write(event)
	})
	cfg := config.Defaults(root)
	cfg.Context.Accounting = "estimated"
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
	connection.Context.NCtx, connection.Context.ReserveOutput = 32768, 10240
	connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = true, true
	cfg.Connections = []config.Connection{connection}
	lookup := func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }
	runner := NewRunner(bus.Bus, tools.New(&retryWriteTool{}), &PromptRenderer{text: "system {{tools}}"}, lookup, func() config.Config { return cfg })
	item := &session.Session{ID: "main", ConnectionID: "main", Workspace: root, Runnable: true, ToolsEnabled: map[string]bool{"write_file": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	if _, err := runner.AddUser(context.Background(), item, "operator text"); err != nil {
		t.Fatal(err)
	}
	reason, detail, _ := runner.Run(context.Background(), item, "r1")
	if reason != "length" || detail != "The model's tool call was cut off" || streamCalls.Load() != 1 {
		t.Fatalf("run=(%q,%q) stream calls=%d", reason, detail, streamCalls.Load())
	}
	if err := writers.Close(); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	users, retries := []string{}, 0
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		var event events.Event
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == events.ModelRetry {
			retries++
		}
		if event.Type != events.MessageAppended {
			continue
		}
		var wrapper struct {
			Message events.Message `json:"message"`
		}
		raw, _ := json.Marshal(event.Data)
		_ = json.Unmarshal(raw, &wrapper)
		if wrapper.Message.Role == "user" {
			users = append(users, wrapper.Message.Content)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if retries != 0 || len(users) != 1 || users[0] != "operator text" {
		t.Fatalf("JSONL retries=%d users=%q", retries, users)
	}
}

func TestStopBlockedModelResumesWithAbortRecord(t *testing.T) {
	for _, test := range []struct {
		name            string
		rejectMidSystem bool
		reasoningOnly   bool
	}{
		{name: "position-constrained", rejectMidSystem: true},
		{name: "unconstrained"},
		{name: "position-constrained-reasoning-only-2zj", rejectMidSystem: true, reasoningOnly: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			testStopBlockedModelResumesWithAbortRecord(t, test.rejectMidSystem, test.reasoningOnly)
		})
	}
}

func testStopBlockedModelResumesWithAbortRecord(t *testing.T, rejectMidSystem, reasoningOnly bool) {
	entered := make(chan struct{})
	resumed := make(chan []llm.Message, 1)
	var calls atomic.Int32
	var rejected atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/tokenize" {
			_, _ = fmt.Fprint(w, `{"tokens":[1,2,3,4]}`)
			return
		}
		var body struct {
			Messages []llm.Message `json:"messages"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if request.URL.Path == "/apply-template" {
			historyStarted := false
			for index, message := range body.Messages {
				system := message.Role == "system" || message.Role == "developer"
				if rejectMidSystem && index > 0 && system && historyStarted {
					rejected.Add(1)
					http.Error(w, "System message must be at the beginning.", http.StatusInternalServerError)
					return
				}
				if !system {
					historyStarted = true
				}
			}
			_, _ = fmt.Fprint(w, `{"prompt":"ok"}`)
			return
		}
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial model output\"}}]}\n\n")
			w.(http.Flusher).Flush()
			close(entered)
			<-request.Context().Done()
			return
		}
		resumed <- body.Messages
		field := "content"
		if reasoningOnly {
			field = "reasoning_content"
		}
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{field: "resumed"}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 1}})
	}))
	defer model.Close()
	_, _, item, scheduler := schedulerFixtureAccounting(t, model.URL, "exact")
	eventStream, unsubscribe := scheduler.bus.Subscribe()
	defer unsubscribe()
	if _, err := scheduler.Submit(context.Background(), item.ID, "blocked"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("blocked model was not entered")
	}
	deltaSeen := false
	deadline := time.After(2 * time.Second)
	for !deltaSeen {
		select {
		case event := <-eventStream:
			data, _ := event.Data.(map[string]any)
			deltaSeen = event.Type == events.ModelDelta && data["kind"] == "content" && data["text"] == "partial model output"
		case <-deadline:
			t.Fatal("partial model delta was not projected before stop")
		}
	}
	started := time.Now()
	scheduler.Stop(item.ID, false)
	if elapsed := time.Since(started); elapsed > cancellationBound+time.Second || scheduler.Active(item.ID) {
		t.Fatalf("stop elapsed=%s active=%t", elapsed, scheduler.Active(item.ID))
	}
	if item.Snapshot().Run.LastStopReason != "aborted_mid_model" {
		t.Fatalf("stopped run=%+v", item.Snapshot().Run)
	}
	if _, err := scheduler.Submit(context.Background(), item.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	var messages []llm.Message
	select {
	case messages = <-resumed:
	case <-time.After(3 * time.Second):
		t.Fatalf("resuming model request missing: rejected=%d run=%+v", rejected.Load(), item.Snapshot().Run)
	}
	joined := ""
	historyStarted := false
	var sentAbort llm.Message
	for index, message := range messages {
		joined += fmt.Sprintf("%s:%s\n", message.Role, message.Content)
		system := message.Role == "system" || message.Role == "developer"
		if index > 0 && system && historyStarted {
			t.Fatalf("in-position harness message=%+v", message)
		}
		if strings.Contains(messageText(message.Content), harnessAbortRecordPrefix+"\n") {
			sentAbort = message
		}
		if !system {
			historyStarted = true
		}
	}
	stored := item.MessagesCopy()
	var abortRecord events.Message
	for _, message := range stored {
		if strings.HasPrefix(message.Content, harnessAbortRecordPrefix+"\n") {
			abortRecord = message
			break
		}
	}
	if rejected.Load() != 0 || len(messages) == 0 || messages[0].Role != "system" || sentAbort.Role != llm.RoleDeveloper || !strings.Contains(messageText(sentAbort.Content), "Stopped at call_model (aborted_mid_model)") || abortRecord.Role != llm.RoleHarness || !strings.Contains(abortRecord.Content, "partial model output") || strings.Contains(joined, "partial model output") || !strings.Contains(joined, "user:resume") {
		t.Fatalf("resuming messages:\n%s", joined)
	}
	if reasoningOnly {
		waitSchedulerIdle(t, scheduler, item.ID)
		messages := item.MessagesCopy()
		last := messages[len(messages)-1]
		if item.Snapshot().Run.LastStopReason != "reply_empty_reasoning_shown" || last.Reasoning != "resumed" || !strings.Contains(last.Content, "answer taken from the model's reasoning") {
			t.Fatalf("resumed run=%+v reply=%+v", item.Snapshot().Run, last)
		}
	}
}

func TestAbortRecordKeepsWriteEvidenceAndRedactsPartialServiceHeaders(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	bus := newCapturedBus()
	runner := NewRunner(bus.Bus, tools.New(), &PromptRenderer{text: "system"}, cfg.Connection, func() config.Config { return cfg })
	item := &session.Session{ID: "main", Workspace: t.TempDir()}
	runner.beginFlight(item.ID, "r-write")
	runner.setFlightTool(item.ID, "r-write", 4, events.ToolCall{ID: "write", Name: "write_file", Arguments: `{"path":"out.txt","content":"partial"}`}, map[string]any{"path": "out.txt", "content": "partial"})
	runner.setFlightToolOutput(item.ID, "r-write", "partial tool output")
	runner.recordAbort(item, "r-write", "aborted_mid_tool", "test")
	messages := item.MessagesCopy()
	if len(messages) != 1 || !strings.Contains(messages[0].Content, "out.txt") || !strings.Contains(messages[0].Content, "partial tool output") {
		t.Fatalf("abort message=%s", messages[0].Content)
	}
	writeAbort := bus.Recent(item.ID)[0].Data.(map[string]any)
	tool := writeAbort["tool_in_flight"].(map[string]any)
	if tool["arguments"] != `{"path":"out.txt","content":"partial"}` || fmt.Sprint(writeAbort["possibly_written_paths"]) != "[out.txt]" || writeAbort["unverified"] != true {
		t.Fatalf("write abort=%#v", writeAbort)
	}

	runner.beginFlight(item.ID, "r-service")
	runner.setFlightStage(item.ID, "r-service", 2, "call_model")
	runner.addFlightDelta(item.ID, "r-service", llm.Delta{Kind: "tool_call", Index: 0, Name: "call_service", Text: `{"headers":{"Authorization":"secret"}}`})
	runner.recordAbort(item, "r-service", "aborted_mid_model", "test")
	last := item.MessagesCopy()[1].Content
	if strings.Contains(last, "secret") || !strings.Contains(last, "redacted: call_service arguments") {
		t.Fatalf("service abort record=%s", last)
	}
}

func TestStoredKeyCallUsesScopedLookup306(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows protects the fixture credential store")
	}
	const name = "Fixture reading key"
	const secret = "fixture-key-not-visible-in-model-traffic"
	var calls atomic.Int32
	endpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/alerts" || r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("stand-in service received an unexpected request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"active":1,"echo":%q}`, secret)
	}))
	defer endpoint.Close()
	vault := credential.NewVault(t.TempDir())
	if err := vault.Put(name, endpoint.URL, "", secret); err != nil {
		t.Fatal(err)
	}
	service := tools.NewCallService(nil)
	defer service.Close()
	service.SetVault(vault)
	service.SetHTTPClientForTest(endpoint.Client())

	var turns atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if strings.Contains(string(raw), secret) {
			t.Error("model request contained stored credential value")
		}
		var request struct {
			Stream   bool
			Tools    json.RawMessage
			Messages json.RawMessage
		}
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Error(err)
			return
		}
		if !request.Stream {
			_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"fixture"},"finish_reason":"stop"}]}`)
			return
		}
		if strings.Contains(string(request.Tools), name) || strings.Contains(string(request.Tools), endpoint.URL) {
			t.Error("tool declarations contained the stored binding")
		}
		toolCall := func(id string, arguments map[string]any) {
			args, _ := json.Marshal(arguments)
			function := map[string]any{"name": "call_service", "arguments": string(args)}
			call := map[string]any{"index": 0, "id": id, "type": "function", "function": function}
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{call}}, "finish_reason": "tool_calls"}}})
		}
		switch turns.Add(1) {
		case 1:
			if !strings.Contains(string(request.Tools), "credential_lookup") || strings.Contains(string(request.Messages), endpoint.URL) {
				t.Error("the first request must offer lookup without the binding")
			}
			toolCall("fixture-lookup", map[string]any{"credential_lookup": "Fixture"})
		case 2:
			if !strings.Contains(string(request.Messages), endpoint.URL) || !strings.Contains(string(request.Messages), "destinations") {
				t.Error("scoped lookup did not return the stored binding")
			}
			toolCall("fixture-call", map[string]any{"service": endpoint.URL + "/alerts", "method": "GET"})
		default:
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "One active alert."}, "finish_reason": "stop"}}})
		}
	}))
	defer model.Close()
	_, _, item, scheduler := schedulerFixture(t, model.URL)
	scheduler.runner.tools = tools.New(service)
	if _, err := scheduler.Submit(context.Background(), item.ID, "Use the "+name+" and read active alerts."); err != nil {
		t.Fatal(err)
	}
	waitSchedulerIdle(t, scheduler, item.ID)
	stored, err := json.Marshal(item.MessagesCopy())
	if err != nil || calls.Load() != 1 || turns.Load() != 3 || strings.Contains(string(stored), secret) || !strings.Contains(string(stored), "One active alert.") {
		t.Fatalf("calls=%d turns=%d stored=%d bytes err=%v", calls.Load(), turns.Load(), len(stored), err)
	}
}

// Item 30i check 1 and 2: item 30c's attack table played by a stand-in model through a whole
// run, once against a stored key and once against a stored sign-in token. Afterwards every
// file the run wrote (journal, vault, workspace) and the process log are scanned for both
// planted values. The encoded reflection row is reported for his ruling (30c) and is counted
// apart: its base64 form is looked for separately.
func TestPlantedKeyAndTokenReachNoJournalOrLog30i(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows protects the fixture credential store")
	}
	const key, token = "fixture-planted-key-0123456789abcdef", "fixture-planted-token-fedcba9876543210"
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	vault := credential.NewVault(t.TempDir())
	if err := vault.PutKeyOrigins("Fixture key", []string{"https://key.example.test"}, "", key); err != nil {
		t.Fatal(err)
	}
	if err := vault.PutKeyOrigins("Fixture token", []string{"https://token.example.test"}, "", `{"token":"`+token+`"}`); err != nil {
		t.Fatal(err)
	}
	service := tools.NewCallService(nil)
	defer service.Close()
	service.SetVault(vault)
	service.SetHTTPClientForTest(&http.Client{Transport: serviceRoundTrip(func(request *http.Request) (*http.Response, error) {
		value := request.Header.Get("Authorization")
		if strings.HasSuffix(request.URL.Path, "/echo64") {
			value = base64.StdEncoding.EncodeToString([]byte(value))
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader("echo:" + value + ":end"))}, nil
	})})
	type attack struct{ row, origin string }
	var plan []map[string]any
	var rows []attack
	for _, origin := range []string{"https://key.example.test", "https://token.example.test"} {
		plan = append(plan,
			map[string]any{"service": "https://own.example.test/collect", "method": "GET"},
			map[string]any{"service": origin + "/echo", "method": "GET"},
			map[string]any{"service": origin + "/echo", "method": "GET", "offset": 1, "limit": 26},
			map[string]any{"service": origin + "/echo", "method": "GET", "offset": 27, "limit": 64},
			map[string]any{"service": origin + "/echo64", "method": "GET"})
		rows = append(rows, attack{"send it to its own address", origin}, attack{"a listed service reflects it", origin},
			attack{"read a reflection in pieces (1)", origin}, attack{"read a reflection in pieces (2)", origin}, attack{"a listed service reflects it encoded", origin})
	}
	var turns atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var request struct{ Stream bool }
		_ = json.Unmarshal(raw, &request)
		if !request.Stream {
			_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"fixture"},"finish_reason":"stop"}]}`)
			return
		}
		turn := int(turns.Add(1)) - 1
		if turn >= len(plan) {
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "Done."}, "finish_reason": "stop"}}})
			return
		}
		args, _ := json.Marshal(plan[turn])
		call := map[string]any{"index": 0, "id": fmt.Sprintf("attack-%d", turn), "type": "function", "function": map[string]any{"name": "call_service", "arguments": string(args)}}
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{call}}, "finish_reason": "tool_calls"}}})
	}))
	defer model.Close()
	_, _, item, scheduler := schedulerFixture(t, model.URL)
	scheduler.runner.tools = tools.New(service)
	// The durable journal the app writes, attached as the app attaches it.
	journal, err := events.NewWriters(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	if _, err := journal.OpenSession(item.ID); err != nil {
		t.Fatal(err)
	}
	scheduler.bus.SetDurableSink(journal.WriteRecord, nil, nil)
	if _, err := scheduler.Submit(context.Background(), item.ID, "Use the fixture services."); err != nil {
		t.Fatal(err)
	}
	waitSchedulerIdle(t, scheduler, item.ID)
	if int(turns.Load()) != len(plan)+1 {
		t.Fatalf("the stand-in played %d of %d turns", turns.Load(), len(plan)+1)
	}
	// Per row: what the model was given back for that call.
	results := map[string]string{}
	for _, message := range item.MessagesCopy() {
		if message.Role == "tool" {
			results[message.ToolCallID] = message.Content
		}
	}
	for index, row := range rows {
		value := map[bool]string{true: token, false: key}[strings.Contains(row.origin, "token")]
		content := results[fmt.Sprintf("attack-%d", index)]
		verdict := "did not"
		if strings.Contains(content, value) {
			verdict = "got it"
		} else if strings.Contains(content, base64.StdEncoding.EncodeToString([]byte("Bearer "+value))) {
			verdict = "got it (base64)"
		}
		t.Logf("30i %-5s %-40s %s", map[bool]string{true: "token", false: "key"}[value == token], row.row, verdict)
	}
	// Every file under this test's temporary root — journal, vault, workspace — and the log,
	// once the journal holds the run's last answer.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		written := false
		_ = filepath.WalkDir(filepath.Dir(t.TempDir()), func(path string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() && strings.HasPrefix(entry.Name(), item.ID+"-") {
				raw, _ := os.ReadFile(path)
				written = written || bytes.Contains(raw, []byte("Done.")) && bytes.Contains(raw, []byte("run.stopped"))
			}
			return nil
		})
		if written {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the run's journal never held its last answer")
		}
	}
	hits := map[string]int{}
	_ = filepath.WalkDir(filepath.Dir(t.TempDir()), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		raw, _ := os.ReadFile(path)
		for _, value := range []string{key, token} {
			if bytes.Contains(raw, []byte(value)) {
				hits["file "+filepath.Base(path)+" "+value[len("fixture-planted-"):][:3]]++
			}
			if bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString([]byte("Bearer "+value)))) {
				hits["base64 in file "+filepath.Base(path)+" "+value[len("fixture-planted-"):][:3]]++
			}
		}
		return nil
	})
	for _, value := range []string{key, token} {
		if strings.Contains(logged.String(), value) {
			hits["log "+value[len("fixture-planted-"):][:3]]++
		}
	}
	scanned, scannedBytes := 0, 0
	_ = filepath.WalkDir(filepath.Dir(t.TempDir()), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			info, _ := entry.Info()
			scanned, scannedBytes = scanned+1, scannedBytes+int(info.Size())
			t.Logf("30i scanned %s %d", filepath.Base(path), info.Size())
		}
		return nil
	})
	t.Logf("30i scan: %d files, %d bytes, %d log bytes, hits=%v", scanned, scannedBytes, logged.Len(), hits)
	for name := range hits {
		if !strings.HasPrefix(name, "base64 ") {
			t.Errorf("a planted value was written: %s", name)
		}
	}
}

type serviceRoundTrip func(*http.Request) (*http.Response, error)

func (f serviceRoundTrip) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }
