package web

import (
	"context"
	"encoding/json"
	"io"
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

type agentConnectionFixture struct {
	writers   *events.Writers
	server    *Server
	scheduler *agent.Scheduler
	registry  *session.Registry
	session   *session.Session
	oldID     string
	newID     string
}

func TestVisualizationToggleAndAgentEditKeepLegacyBinding(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeModelDone(w) }))
	defer model.Close()
	fixture := newAgentConnectionFixture(t, model.URL, model.URL)
	server := fixture.server
	server.mu.Lock()
	server.cfg.Agents[0].B, server.cfg.Agents[0].Model = fixture.oldID, "legacy-model"
	server.cfg.Connections[0].AgentProfile, server.cfg.Connections[1].AgentProfile = "", ""
	server.mu.Unlock()
	post := func(path, body string, handler http.HandlerFunc) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		handler(recorder, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		return recorder
	}
	verify := func(cfg config.Config) {
		t.Helper()
		connection, found := cfg.AgentConnection("coder", "b")
		if !found || connection.ID != fixture.oldID || connection.Model != "legacy-model" {
			t.Fatalf("legacy model assignment changed: %+v", connection)
		}
	}
	verify(server.ConfigSnapshot())
	if response := post("/api/agents", `{"action":"update","id":"coder","thinking":false}`, server.agentsEndpoint); response.Code != 200 {
		t.Fatalf("update: %d %s", response.Code, response.Body)
	}
	verify(server.ConfigSnapshot())
	if response := post("/api/agents", `{"action":"update","id":"coder","name":"","thinking":true}`, server.agentsEndpoint); response.Code != 400 {
		t.Fatalf("invalid update: %d %s", response.Code, response.Body)
	}
	verify(server.ConfigSnapshot())
	fixture.session.RecordModelTurn()
	response := post("/api/tools/visualization", `{"session_id":"`+fixture.session.ID+`","enabled":false}`, server.toggleTool)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"deferred":true`) || !fixture.session.ToolEnabled("visualization") {
		t.Fatalf("frozen chat response: %d %s", response.Code, response.Body)
	}
	fresh, err := fixture.registry.Create("fresh", "coder", t.TempDir())
	if err != nil || fresh.ToolEnabled("visualization") || fresh.Snapshot().ConnectionID != fixture.oldID {
		t.Fatalf("fresh chat lost binding or retained disabled tool: %v", err)
	}
	verify(server.ConfigSnapshot())
	saved, _, _, err := config.Load(server.configPath)
	if err != nil {
		t.Fatal(err)
	}
	verify(*saved)
	savedAgent, _ := saved.Agent("coder")
	if !savedAgent.ToolsetCustomized || strings.Contains(strings.Join(savedAgent.Toolset, ","), "visualization") {
		t.Fatalf("saved tool restriction was not retained: %+v", savedAgent)
	}
}

func TestAgentConnectionChangeWaitsForIdleThenUsesNewServer(t *testing.T) {
	oldStarted := make(chan struct{})
	releaseOld := make(chan struct{})
	var oldCalls atomic.Int64
	oldModel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldCalls.Add(1)
		select {
		case <-oldStarted:
		default:
			close(oldStarted)
		}
		select {
		case <-releaseOld:
			writeModelDone(w)
		case <-r.Context().Done():
		}
	}))
	defer oldModel.Close()
	newStarted := make(chan struct{})
	var newCalls atomic.Int64
	newModel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		newCalls.Add(1)
		select {
		case <-newStarted:
		default:
			close(newStarted)
		}
		writeModelDone(w)
	}))
	defer newModel.Close()
	fixture := newAgentConnectionFixture(t, oldModel.URL, newModel.URL)

	if _, err := fixture.scheduler.Submit(context.Background(), fixture.session.ID, "first"); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, oldStarted, "first request did not reach original server")
	response := postAgentConnection(t, fixture.server, "coder", `{"action":"set","role":"b","connection_id":"new"}`)
	if response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), `"status":"pending"`) {
		t.Fatalf("pending status=%d body=%s", response.Code, response.Body)
	}
	if got := fixture.server.ConfigSnapshot().Agents[0].B; got != "" {
		t.Fatalf("binding changed during run: %s", got)
	}
	if got := fixture.session.Snapshot().ConnectionID; got != fixture.oldID {
		t.Fatalf("session changed during run: %s", got)
	}

	close(releaseOld)
	waitFor(t, func() bool {
		return !fixture.scheduler.Active(fixture.session.ID) && fixture.session.Snapshot().ConnectionID == fixture.newID
	}, "pending binding was not applied at idle")
	if got := fixture.session.Snapshot().ConnectionID; got != fixture.newID {
		t.Fatalf("session binding=%s, want %s", got, fixture.newID)
	}
	if _, err := fixture.scheduler.Submit(context.Background(), fixture.session.ID, "second"); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, newStarted, "next request did not reach new server")
	waitFor(t, func() bool { return !fixture.scheduler.Active(fixture.session.ID) }, "second run did not finish")
	if oldCalls.Load() != 1 || newCalls.Load() != 1 {
		t.Fatalf("model calls old=%d new=%d", oldCalls.Load(), newCalls.Load())
	}
}

func TestAgentConnectionChangeAppliesAfterStop(t *testing.T) {
	oldStarted := make(chan struct{})
	releaseOld := make(chan struct{})
	oldModel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-oldStarted:
		default:
			close(oldStarted)
		}
		select {
		case <-releaseOld:
			writeModelDone(w)
		case <-r.Context().Done():
		}
	}))
	defer oldModel.Close()
	newModel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeModelDone(w) }))
	defer newModel.Close()
	fixture := newAgentConnectionFixture(t, oldModel.URL, newModel.URL)

	if _, err := fixture.scheduler.Submit(context.Background(), fixture.session.ID, "stop me"); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, oldStarted, "request did not reach original server")
	if response := postAgentConnection(t, fixture.server, "coder", `{"action":"set","role":"b","connection_id":"new"}`); response.Code != http.StatusAccepted {
		t.Fatalf("pending status=%d body=%s", response.Code, response.Body)
	}
	eventStream, unsubscribe := fixture.server.bus.Subscribe()
	defer unsubscribe()
	stopDone := make(chan struct{})
	go func() {
		fixture.scheduler.Stop(fixture.session.ID, false)
		close(stopDone)
	}()
	waitEventType(t, eventStream, events.RunStopping, "run did not enter stopping state")
	close(releaseOld)
	// Hosted Windows finished this test in 5.45 s after the 3 s helper expired;
	// ten seconds keeps a loaded runner from turning a completed STOP into a red.
	waitSignalWithin(t, stopDone, 10*time.Second, "STOP did not finish")
	waitFor(t, func() bool { return fixture.session.Snapshot().ConnectionID == fixture.newID }, "STOP did not apply pending binding")
}

func TestAgentConnectionChangeCanBeCancelled(t *testing.T) {
	oldStarted := make(chan struct{})
	releaseOld := make(chan struct{})
	oldModel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-oldStarted:
		default:
			close(oldStarted)
		}
		select {
		case <-releaseOld:
			writeModelDone(w)
		case <-r.Context().Done():
		}
	}))
	defer oldModel.Close()
	newModel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeModelDone(w) }))
	defer newModel.Close()
	fixture := newAgentConnectionFixture(t, oldModel.URL, newModel.URL)

	if _, err := fixture.scheduler.Submit(context.Background(), fixture.session.ID, "keep old"); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, oldStarted, "request did not reach original server")
	if response := postAgentConnection(t, fixture.server, fixture.session.AgentID, `{"action":"set","connection_id":"new"}`); response.Code != http.StatusAccepted {
		t.Fatalf("pending status=%d body=%s", response.Code, response.Body)
	}
	if response := postAgentConnection(t, fixture.server, fixture.session.AgentID, `{"action":"set","connection_id":"old"}`); response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), `"status":"pending"`) {
		t.Fatalf("current selection must preserve pending change: status=%d body=%s", response.Code, response.Body)
	}
	if response := postAgentConnection(t, fixture.server, fixture.session.AgentID, `{"action":"cancel"}`); response.Code != http.StatusOK {
		t.Fatalf("cancel status=%d body=%s", response.Code, response.Body)
	}
	close(releaseOld)
	waitFor(t, func() bool { return !fixture.scheduler.Active(fixture.session.ID) }, "run did not finish")
	if got := fixture.server.ConfigSnapshot().Agents[0].B; got != "" {
		t.Fatalf("cancelled binding changed to %s", got)
	}
}

func newAgentConnectionFixture(t *testing.T, oldURL, newURL string, previous ...agentConnectionFixture) agentConnectionFixture {
	t.Helper()
	root := t.TempDir()
	var restored *projection.Snapshot
	if len(previous) > 0 {
		old := previous[0]
		root = old.server.roots.Data
		state, err := projection.ProjectFileState(filepath.Join(root, "chats", old.session.ID+".jsonl"), 0)
		if err != nil {
			t.Fatal(err)
		}
		restored = &state
		old.server.Close()
		old.writers.Close()
	}
	if evidenceRoot := os.Getenv("AGENTB_W4_EVIDENCE"); evidenceRoot != "" {
		root = filepath.Join(evidenceRoot, t.Name())
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Defaults(root)
	cfg.Context.Accounting = "estimated"
	cfg.Run.MaxConcurrent = 1
	oldConnection := runnableTestConnection("old")
	oldConnection.BaseURL, oldConnection.RequestTimeoutS = oldURL, 30
	newConnection := runnableTestConnection("new")
	newConnection.BaseURL, newConnection.RequestTimeoutS = newURL, 30
	oldConnection.AgentProfile, newConnection.AgentProfile = "coder", "coder"
	cfg.Connections = []config.Connection{oldConnection, newConnection}
	cfg.Agents = []config.Agent{{Name: "Coder", OwnerID: config.NewAgentOwnerID(), Toolset: config.FullToolset()}}
	if restored != nil {
		cfg.Agents[0].OwnerID = restored.OwnerID
	}
	configPath := filepath.Join(root, "harness.json")
	if err := cfg.Save(configPath); err != nil {
		t.Fatal(err)
	}
	bus := events.NewBus()
	writers, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	bus.SetSink(writers.Write)
	t.Cleanup(func() { _ = writers.Close() })
	server := newTestServer(t, &cfg, configPath, root, RuntimeRoots{Application: root, Data: root, Workspace: root}, bus)
	registry := session.NewRegistry(bus, writers, server.Connection, 0, server.ConfigSnapshot)
	server.SetRegistry(registry)
	var item *session.Session
	if restored == nil {
		item, err = registry.Create("main", "coder", root)
	} else {
		raw, _ := json.Marshal(restored)
		var saved session.Snapshot
		if err = json.Unmarshal(raw, &saved); err != nil {
			t.Fatal(err)
		}
		item, err = registry.RestoreWithTranscript(saved, restored.Chat)
	}
	if err != nil {
		t.Fatal(err)
	}
	promptPath := filepath.Join(root, "system.md")
	if err := os.WriteFile(promptPath, []byte("system {{tools}} {{memory}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	renderer, err := agent.LoadTemplate(promptPath)
	if err != nil {
		t.Fatal(err)
	}
	toolset := tools.New()
	toolset.Configure(cfg)
	runner := agent.NewRunner(bus, toolset, renderer, server.Connection, server.ConfigSnapshot)
	scheduler := agent.NewScheduler(runner, registry, bus, server.ConfigSnapshot)
	server.SetRuntime(scheduler, runner, renderer)
	if restored != nil {
		runner.ReserveIDs(10000)
		scheduler.ReserveIDs(10000)
	}
	return agentConnectionFixture{writers: writers, server: server, scheduler: scheduler, registry: registry, session: item, oldID: oldConnection.ID, newID: newConnection.ID}
}

func postAgentConnection(t *testing.T, server *Server, agentID, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/agents/"+agentID+"/connection", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}

func writeModelDone(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n"))
}

func waitSignal(t *testing.T, signal <-chan struct{}, message string) {
	t.Helper()
	waitSignalWithin(t, signal, 3*time.Second, message)
}

func waitSignalWithin(t *testing.T, signal <-chan struct{}, limit time.Duration, message string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(limit):
		t.Fatal(message)
	}
}

func waitFor(t *testing.T, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !condition() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !condition() {
		t.Fatal(message)
	}
}

func waitEventType(t *testing.T, stream <-chan events.Event, eventType, message string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case event := <-stream:
			if event.Type == eventType {
				return
			}
		case <-deadline:
			t.Fatal(message)
		}
	}
}

// Item 2ln (a), (c) and (d). [[2iq]] built the Agents table in v1.16.0 and found
// the operator's ask -- "assign a model to an agent" -- could not be met: this
// route wrote agent.B and nothing else, so two of three rows were read-only.

// (b): c and d are written straight through, because no session is bound to them
// and there is nothing to defer. b's deferral is [[2ia]]'s and is untouched --
// the tests above this one still prove it.

func TestAgentCRUDProtectsBuiltInAndRebindsOneChat2s6(t *testing.T) {
	requests := make(chan string, 12)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			body, _ := io.ReadAll(r.Body)
			requests <- string(body)
		}
		writeModelDone(w)
	}))
	defer model.Close()
	fixture := newAgentConnectionFixture(t, model.URL, model.URL)
	fixture.server.mu.Lock()
	fixture.server.cfg.Agents[0].Name = "agent_b"
	for index := range fixture.server.cfg.Connections {
		fixture.server.cfg.Connections[index].AgentProfile = ""
	}
	if err := fixture.server.saveProfileConfig(*fixture.server.cfg); err != nil {
		fixture.server.mu.Unlock()
		t.Fatal(err)
	}
	fixture.server.mu.Unlock()
	if err := fixture.server.registry.SetAgent(fixture.session.ID, "agent_b"); err != nil {
		t.Fatal(err)
	}
	post := func(body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		fixture.server.agentsEndpoint(recorder, httptest.NewRequest(http.MethodPost, "/api/agents", strings.NewReader(body)))
		return recorder
	}
	if result := post(`{"action":"add","name":"Research"}`); result.Code != http.StatusOK {
		t.Fatalf("add=%d %s", result.Code, result.Body)
	}
	if agent, _ := fixture.server.ConfigSnapshot().Agent("research"); agent == nil || !agent.Thinking {
		t.Fatalf("new agent thinking=%#v", agent)
	}
	if result := post(`{"action":"add","name":"agent_a"}`); result.Code != http.StatusBadRequest {
		t.Fatalf("reserved name=%d", result.Code)
	}
	if result := post(`{"action":"duplicate","source_id":"research","name":"Copy"}`); result.Code != http.StatusOK {
		t.Fatalf("duplicate=%d %s", result.Code, result.Body)
	}
	if result := post(`{"action":"update","id":"copy","name":"Analyst","prompt":"begin here","tools":["read_file"],"private":true}`); result.Code != http.StatusOK {
		t.Fatalf("rename=%d %s", result.Code, result.Body)
	}
	if agent, ok := fixture.server.ConfigSnapshot().Agent("analyst"); !ok || agent.Prompt != "begin here" || !agent.Private || len(agent.Toolset) != 1 {
		t.Fatalf("renamed agent=%#v, %v", agent, ok)
	}
	if result := post(`{"action":"update","id":"analyst","thinking":false}`); result.Code != http.StatusOK {
		t.Fatalf("thinking-only custom update=%d %s", result.Code, result.Body)
	}
	if agent, ok := fixture.server.ConfigSnapshot().Agent("analyst"); !ok || agent.Thinking || agent.Name != "Analyst" || agent.Prompt != "begin here" || !agent.Private || len(agent.Toolset) != 1 || agent.Toolset[0] != "read_file" {
		t.Fatalf("thinking-only custom update changed another field: %#v, %v", agent, ok)
	}
	// Item 30d: the endpoint no longer has a persistent PowerShell field; a request that
	// still carries one is refused by name and changes nothing.
	if result := post(`{"action":"update","id":"analyst","powershell":"full"}`); result.Code != http.StatusBadRequest || !strings.Contains(result.Body.String(), "powershell") {
		t.Fatalf("removed persistent PowerShell field=%d %s", result.Code, result.Body)
	}
	if agent, ok := fixture.server.ConfigSnapshot().Agent("analyst"); !ok || agent.Thinking || agent.Name != "Analyst" || agent.Prompt != "begin here" || !agent.Private || len(agent.Toolset) != 1 || agent.Toolset[0] != "read_file" {
		t.Fatalf("stale persistent PowerShell field changed a field: %#v, %v", agent, ok)
	}
	if result := postAgentConnection(t, fixture.server, "research", `{"action":"set","connection_id":"old"}`); result.Code != http.StatusOK {
		t.Fatalf("assign profile=%d %s", result.Code, result.Body)
	}
	if err := fixture.server.registry.SetConnection(fixture.session.ID, "old"); err != nil {
		t.Fatal(err)
	}
	if result := post(`{"action":"update","id":"agent_b","name":"renamed"}`); result.Code != http.StatusBadRequest {
		t.Fatalf("rename built-in=%d", result.Code)
	}
	if result := post(`{"action":"update","id":"agent_b","thinking":false}`); result.Code != http.StatusOK {
		t.Fatalf("thinking=%d %s", result.Code, result.Body)
	}
	if agent, _ := fixture.server.ConfigSnapshot().Agent("agent_b"); agent == nil || agent.Thinking {
		t.Fatalf("built-in thinking switch did not save: %#v", agent)
	}
	if err := fixture.server.registry.SetAgent(fixture.session.ID, "agent_b"); err != nil {
		t.Fatal(err)
	}
	if err := fixture.server.registry.ApplyAgentBinding("agent_b"); err != nil {
		t.Fatal(err)
	}
	if fixture.session.ToolEnabled("powershell_session") || fixture.session.ToolEnabled("powershell_session:full") {
		t.Fatal("a persistent PowerShell tool is offered")
	}
	if result := post(`{"action":"update","id":"research","prompt":"Use the original instructions.","tools":["todo"]}`); result.Code != http.StatusOK {
		t.Fatalf("update=%d %s", result.Code, result.Body)
	}
	fixture.server.registry.SetAgentMemoryLoader(func(context.Context, string, string) (string, string, error) {
		return "- Retained memory fixture", "", nil
	})
	if err := fixture.server.registry.SetAgent(fixture.session.ID, "research"); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.scheduler.Submit(context.Background(), fixture.session.ID, "before deletion"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !fixture.scheduler.Active(fixture.session.ID) }, "pre-delete run did not finish")
	before := fixture.session.Snapshot()
	if result := post(`{"action":"delete","id":"agent_b"}`); result.Code != http.StatusBadRequest {
		t.Fatalf("delete built-in=%d", result.Code)
	}
	if result := post(`{"action":"update","id":"agent_b","prompt":"changed","tools":["read_file"]}`); result.Code != http.StatusBadRequest {
		t.Fatalf("edit built-in definition=%d", result.Code)
	}
	if result := post(`{"action":"delete","id":"research"}`); result.Code != http.StatusOK {
		t.Fatalf("delete=%d %s", result.Code, result.Body)
	}
	if got := fixture.session.Snapshot().AgentID; got != "research" {
		t.Fatalf("profile changed before the next message: %q", got)
	}
	eventStream, unsubscribe := fixture.server.bus.Subscribe()
	defer unsubscribe()
	if _, err := fixture.scheduler.Submit(context.Background(), fixture.session.ID, "after deletion"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !fixture.scheduler.Active(fixture.session.ID) }, "post-delete run did not finish")
	after := fixture.session.Snapshot()
	if after.AgentID != "research" || after.OwnerID != before.OwnerID || after.ConnectionID != before.ConnectionID ||
		after.PromptAddendum != before.PromptAddendum || after.AgentMemoryContent != before.AgentMemoryContent || !fixture.session.ToolEnabled("todo") || fixture.session.ToolEnabled("shell") {
		t.Fatal("the chat did not retain its deleted agent's settings")
	}
	if _, err := fixture.scheduler.Submit(context.Background(), fixture.session.ID, "another message"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !fixture.scheduler.Active(fixture.session.ID) }, "second post-delete run did not finish")
	for turn := 0; turn < 3; turn++ {
		select {
		case request := <-requests:
			if !strings.Contains(request, "Use the original instructions.") || !strings.Contains(request, "Retained memory fixture") {
				t.Fatal("the request lost the chat's original prompt or memory")
			}
		default:
			t.Fatal("the model did not receive all three requests")
		}
	}
	notices := 0
	for draining := true; draining; {
		select {
		case event := <-eventStream:
			encoded, _ := json.Marshal(event.Data)
			if strings.Contains(string(encoded), session.DeletedAgentNotice) {
				notices++
			}
		default:
			draining = false
		}
	}
	if notices != 1 {
		t.Fatalf("got %d deleted-agent notices, want one", notices)
	}
	reloaded, _, _, err := config.Load(fixture.server.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if connection, ok := reloaded.Connection("old"); !ok || connection.AgentProfile != "" {
		t.Fatalf("deleted profile survived restart on connection: %+v", connection)
	}
}
