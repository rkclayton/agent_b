package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"harness/internal/broker"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/delivery"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/testdelivery"
	"harness/internal/tools"
)

// Item 2kq (c): the dispatcher serves the SAME handlers the local page calls, as the
// paired phone's identity, and the route set is closed.

func TestAppRequestWindowBounds2y7(t *testing.T) {
	var c appRequestCache
	now := time.Now()
	c.now = func() time.Time { return now }
	runs := 0
	run := func() []byte { runs++; return []byte("response") }
	started := time.Now()
	for n := 0; n < appRequestLimit; n++ {
		c.run("pairing", fmt.Sprint(n), run)
	}
	if len(c.entries) != appRequestLimit {
		t.Fatal("count bound not filled")
	}
	c.run("pairing", "0", run)
	if runs != appRequestLimit {
		t.Fatal("oldest was evicted early")
	}
	c.run("pairing", "next", run)
	c.run("pairing", "0", run)
	if runs != appRequestLimit+2 {
		t.Fatal("oldest was not evicted")
	}
	now = now.Add(appRequestLifetime)
	c.run("pairing", "0", run)
	if len(c.entries) != 1 || runs != appRequestLimit+3 {
		t.Fatal("age bound did not expire")
	}
	var restarted appRequestCache
	restarted.run("pairing", "0", run)
	if runs != appRequestLimit+4 {
		t.Fatal("restart retained old results")
	}
	for n := 0; n < 4; n++ {
		c.run("pairing", fmt.Sprint(n), func() []byte { return make([]byte, 8<<20-128) })
	}
	if c.bytes > appRequestBytes || len(c.entries) != 2 {
		t.Fatal("byte bound did not evict oldest")
	}
	t.Logf("full bounds: %d entries; byte-bound=%d; elapsed=%s", appRequestLimit, c.bytes, time.Since(started))
	var group sync.WaitGroup
	for range 30 {
		group.Add(1)
		go func() { defer group.Done(); c.run("pairing", "concurrent", run) }()
	}
	group.Wait()
	if runs != appRequestLimit+5 {
		t.Fatal("concurrent duplicate ran twice")
	}
}

func TestAppMessageRunsOnce2y7(t *testing.T) {
	var calls atomic.Int64
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); writeModelDone(w) }))
	defer model.Close()
	f := newAgentConnectionFixture(t, model.URL, model.URL)
	unit := []byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"message-1","route":"message","body":{"session_id":%q,"text":"fixture"}}`, f.session.ID))
	first := f.server.DispatchAppMessage("pairing", unit)
	if !bytes.Contains(first, []byte(`"status":202`)) && !bytes.Contains(first, []byte(`"status":200`)) {
		t.Fatalf("request refused: %s", first)
	}
	wait := func(want int64) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for calls.Load() < want || f.scheduler.Active(f.session.ID) {
			if time.Now().After(deadline) {
				t.Fatal("stand-in run did not finish")
			}
			time.Sleep(time.Millisecond)
		}
	}
	wait(1)
	for range 2 {
		if next := f.server.DispatchAppMessage("pairing", unit); !bytes.Equal(first, next) {
			t.Fatal("first response changed")
		}
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate request ran again")
	}
	f.server.DispatchAppMessage("pairing", bytes.Replace(unit, []byte("message-1"), []byte("message-2"), 1))
	wait(2)
	if calls.Load() != 2 {
		t.Fatal("different id did not run exactly once")
	}
}

func TestPairedFinalAnswerWithUnchangedTasksFinishes748(t *testing.T) {
	var calls atomic.Int32
	var item *session.Session
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			item.SetTaskItems([]events.TaskItem{{Text: "Review the fixture", Status: "pending"}})
		}
		writeModelDone(w)
	}))
	defer model.Close()
	f := newAgentConnectionFixture(t, model.URL, model.URL)
	item = f.session
	f.server.SetProjection(projection.NewStore(), f.writers)
	send := dispatch(t, f.server, fmt.Sprintf(`{"v":1,"kind":"request","id":"task-run","route":"message","body":{"session_id":%q,"text":"Review the fixture."}}`, item.ID))
	if send.Status != http.StatusAccepted && send.Status != http.StatusOK {
		t.Fatalf("send status %d: %s", send.Status, send.Body)
	}
	waitFor(t, func() bool { return calls.Load() >= 2 && !f.scheduler.Active(item.ID) }, "paired run did not finish")
	reply := dispatch(t, f.server, fmt.Sprintf(`{"v":1,"kind":"request","id":"task-final","route":"chat.open","body":{"session_id":%q}}`, item.ID))
	var body struct{ Snapshot projection.Snapshot }
	if err := json.Unmarshal(reply.Body, &body); reply.Status != http.StatusOK || err != nil {
		t.Fatalf("paired snapshot %d: %v", reply.Status, err)
	}
	if body.Snapshot.Run.LastStopReason != "done" || calls.Load() != 2 {
		t.Fatalf("paired run reason %q, requests %d", body.Snapshot.Run.LastStopReason, calls.Load())
	}
	if bytes.Contains(reply.Body, []byte("tasks_stuck")) || bytes.Contains(reply.Body, []byte("stopped making progress")) {
		t.Fatal("paired chat carried a task failure")
	}
	if tasks := item.TaskItems(); len(tasks) != 1 || tasks[0].Status != "pending" {
		t.Fatal("the paired run changed the open task")
	}
}

func TestAppRequestRunsOnce2y7(t *testing.T) {
	s := dispatchServer(t)
	unit := []byte(`{"v":1,"kind":"request","id":"retry-1","route":"chat.create","body":{}}`)
	first := s.DispatchAppMessage("pairing-1", unit)
	if !bytes.Contains(first, []byte(`"status":201`)) {
		t.Fatal("fixture request failed")
	}
	for range 2 {
		if next := s.DispatchAppMessage("pairing-1", unit); !bytes.Equal(first, next) {
			t.Fatal("duplicate executed again")
		}
	}
	if next := s.DispatchAppMessage("pairing-2", unit); bytes.Equal(first, next) {
		t.Fatal("pairings share request ids")
	}
	s.appRequests = appRequestCache{}
	if next := s.DispatchAppMessage("pairing-1", unit); bytes.Equal(first, next) {
		t.Fatal("non-submit remained durable after eviction")
	}
	other := bytes.Replace(unit, []byte("retry-1"), []byte("retry-2"), 1)
	if next := s.DispatchAppMessage("pairing-1", other); bytes.Equal(first, next) {
		t.Fatal("different id did not run")
	}
}

func dispatchServer(t *testing.T) *Server {
	t.Helper()
	root, err := os.MkdirTemp("", "agentb-dispatch-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	path := filepath.Join(root, "harness.json")
	cfg := config.Defaults(root)
	cfg.Connections[0] = runnableTestConnection("local")
	remote := runnableTestConnection("remote")
	remote.Label, remote.Model, remote.BaseURL, remote.APIKey = "Remote GPU", "model-r", "https://models.example.test:8443/private/v1", "PLANTED-SECRET"
	remote.Capabilities.Vision, remote.Capabilities.DocumentInput, remote.Capabilities.ToolCalls, remote.Capabilities.NCtx = config.VisionReadsImages, true, true, 65536
	cfg.Connections = append(cfg.Connections, remote)
	cfg.Agents = []config.Agent{{Name: "agent_b", B: "local", Toolset: config.FullToolset()}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	writers, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writers.Close() })
	server.SetRegistry(session.NewRegistry(events.NewBus(), writers, server.Connection, 0, server.ConfigSnapshot))
	return server
}

func dispatch(t *testing.T, server *Server, unit string) appResponseUnit {
	t.Helper()
	raw := server.DispatchAppMessage("device-1", []byte(unit))
	var response appResponseUnit
	if err := json.Unmarshal(raw, &response); err != nil {
		t.Fatalf("the dispatcher answered with something that is not a unit: %s", raw)
	}
	if response.V != 1 || response.Kind != "response" {
		t.Fatalf("the answer is not an app-message v1 response: %s", raw)
	}
	return response
}

func TestSkillAuthorRouteExists2xf(t *testing.T) {
	server, registry, writers, _, _, root := consoleServer(t)
	defer writers.Close()
	if err := os.MkdirAll(filepath.Join(root, "prompts"), 0o755); err != nil {
		t.Fatal(err)
	}
	const prompt = "FIELDS ONLY; NEVER STEPS"
	if err := os.WriteFile(filepath.Join(root, "prompts", "skill-author.md"), []byte(prompt), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	server.skillAuthorChat = func(_ context.Context, _ *config.Connection, request llm.Request) (llm.Response, error) {
		calls++
		if len(request.Tools) != 0 || len(request.Messages) != 2 || request.Messages[0].Content != prompt {
			t.Fatalf("request tools=%d messages=%#v", len(request.Tools), request.Messages)
		}
		if calls == 3 {
			return llm.Response{Content: `{"fields":[{"name":"Mystery","type":"text","examples":["x","y"],"everywhere":true}]}`}, nil
		}
		return llm.Response{Content: `{"fields":[{"name":"Protein","type":"number","unit":"g","examples":["8","12"],"everywhere":true}]}`}, nil
	}
	request := `{"v":1,"kind":"request","id":"author-1","route":"skill.author","body":{"id":"author-1","kind":"fields","texts":["Protein 8 g","Protein 12 g"]}}`
	response := dispatch(t, server, request)
	if response.Status != http.StatusOK || response.ID != "author-1" || !strings.Contains(string(response.Body), `"name":"Protein"`) {
		t.Fatalf("first response=%d id=%q body=%s", response.Status, response.ID, response.Body)
	}
	items := registry.List()
	if len(items) != 1 || items[0].Snapshot().Label != "Phone requests" || len(items[0].Snapshot().Messages) != 2 {
		t.Fatalf("first chat=%+v", items)
	}
	firstID := items[0].ID
	transcript := fmt.Sprint(items[0].Snapshot().Messages)
	if !strings.Contains(transcript, `Protein 8 g`) || !strings.Contains(transcript, `"fields"`) {
		t.Fatalf("transcript=%s", transcript)
	}
	second := dispatch(t, server, strings.ReplaceAll(request, "author-1", "author-2"))
	if second.Status != http.StatusOK || len(registry.List()) != 1 || registry.List()[0].ID != firstID || len(registry.List()[0].Snapshot().Messages) != 4 {
		t.Fatalf("second=%d chats=%d snapshot=%+v", second.Status, len(registry.List()), registry.List()[0].Snapshot())
	}
	unknown := dispatch(t, server, strings.ReplaceAll(request, "author-1", "author-3"))
	if unknown.Status != http.StatusUnprocessableEntity || !strings.Contains(string(unknown.Body), `"error"`) {
		t.Fatalf("unknown=%d %s", unknown.Status, unknown.Body)
	}
	tooLong := strings.Repeat("x", skillAuthorTextLimit+1)
	raw, _ := json.Marshal(map[string]any{"v": 1, "kind": "request", "id": "author-4", "route": "skill.author", "body": map[string]any{"id": "author-4", "kind": "fields", "texts": []string{tooLong}}})
	oversized := dispatch(t, server, string(raw))
	if oversized.Status != http.StatusRequestEntityTooLarge || calls != 3 {
		t.Fatalf("oversized=%d calls=%d", oversized.Status, calls)
	}
}

func TestPhoneStateCarriesOnlyTheSafeConnectionSheet2ow(t *testing.T) {
	server := dispatchServer(t)
	response := dispatch(t, server, `{"v":1,"kind":"request","id":"aa","route":"state","body":{}}`)
	if response.Status != 200 {
		t.Fatalf("state = %d %s", response.Status, response.Body)
	}
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(response.Body, &snapshot); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"sessions", "connections"} {
		if _, ok := snapshot[field]; !ok {
			t.Errorf("the snapshot has no %s", field)
		}
	}
	var connections []map[string]any
	if err := json.Unmarshal(snapshot["connections"], &connections); err != nil || len(connections) != 2 {
		t.Fatalf("connections=%v err=%v", connections, err)
	}
	remote := connections[1]
	if len(remote) != 8 {
		t.Errorf("connection carries fields outside the safe sheet: %v", remote)
	}
	for _, field := range []string{"id", "label", "model", "host", "vision", "docs", "tools", "ctx"} {
		if _, ok := remote[field]; !ok {
			t.Errorf("connection has no %s: %v", field, remote)
		}
	}
	if remote["host"] != "models.example.test:8443" || remote["ctx"] != float64(32768) {
		t.Errorf("safe remote=%v", remote)
	}
	rawConnections := string(snapshot["connections"])
	for _, secret := range []string{"PLANTED-SECRET", "/private/v1", "api_key", "credential", "base_url"} {
		if strings.Contains(rawConnections, secret) {
			t.Errorf("phone connection sheet leaked %q", secret)
		}
	}
	for _, state := range []string{"not paired", "broker unreachable", "holding", "phone connected"} {
		server.SetBrokerHost(statusBrokerHost{state: state})
		response = dispatch(t, server, `{"v":1,"kind":"request","id":"aa","route":"state","body":{}}`)
		// 2wx: the broker's status is the PC's; neither phone reads it.
		var body map[string]json.RawMessage
		if err := json.Unmarshal(response.Body, &body); err != nil {
			t.Fatal(err)
		}
		if _, sent := body["broker"]; sent {
			t.Fatalf("phone state carries the broker status while it is %q", state)
		}
	}
	// And the response carries the request's own id, because one response per id is the
	// whole of the return path.
	if response.ID != "aa" {
		t.Fatalf("the response id is %q", response.ID)
	}
}

func TestChatCreateAcceptsOneConnectionAndRefusesUnknownWithoutCreating2ow(t *testing.T) {
	server := dispatchServer(t)
	created := dispatch(t, server, `{"v":1,"kind":"request","id":"bb","route":"chat.create","body":{"label":"from the phone"}}`)
	if created.Status != 200 && created.Status != 201 {
		t.Fatalf("chat.create = %d %s", created.Status, created.Body)
	}
	if !strings.Contains(string(created.Body), "from the phone") {
		t.Errorf("the created chat does not carry the label: %s", created.Body)
	}
	selected := dispatch(t, server, `{"v":1,"kind":"request","id":"bc","route":"chat.create","body":{"label":"on remote","connection_id":"remote"}}`)
	if selected.Status != 201 || !strings.Contains(string(selected.Body), `"agent_id":"agent_b"`) || !strings.Contains(string(selected.Body), `"connection_id":"remote"`) {
		t.Fatalf("selected=%d %s", selected.Status, selected.Body)
	}
	agentID := server.ConfigSnapshot().DefaultAgentID()
	byAgent := dispatch(t, server, `{"v":1,"kind":"request","id":"be","route":"chat.create","body":{"agent_id":"`+agentID+`"}}`)
	if byAgent.Status != 201 || !strings.Contains(string(byAgent.Body), `"agent_id":"`+agentID+`"`) {
		t.Fatalf("agent selected=%d %s", byAgent.Status, byAgent.Body)
	}
	state := dispatch(t, server, `{"v":1,"kind":"request","id":"bf","route":"state"}`)
	if state.Status != 200 || !strings.Contains(string(state.Body), `"agents"`) {
		t.Fatalf("state agents=%d %s", state.Status, state.Body)
	}
	before := len(server.registry.List())
	unknown := dispatch(t, server, `{"v":1,"kind":"request","id":"bd","route":"chat.create","body":{"connection_id":"missing"}}`)
	if unknown.Status != 400 || !strings.Contains(string(unknown.Body), `"field":"connection_id"`) || len(server.registry.List()) != before {
		t.Fatalf("unknown=%d %s sessions=%d->%d", unknown.Status, unknown.Body, before, len(server.registry.List()))
	}
	for _, body := range []string{
		`{"role":"d"}`,
		`{"source_session_id":"main"}`,
	} {
		refused := dispatch(t, server, `{"v":1,"kind":"request","id":"cc","route":"chat.create","body":`+body+`}`)
		if refused.Status != 400 {
			t.Errorf("chat.create with %s = %d, want 400", body, refused.Status)
		}
	}
}

func TestPhoneJoinAndFolderChangesCarryChatListMetadata2qk(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	chat, err := registry.Create("folder phone chat", server.ConfigSnapshot().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	postTree := func(body string) {
		response := httptest.NewRecorder()
		server.chatTree(response, httptest.NewRequest(http.MethodPost, "/api/chats/tree", strings.NewReader(body)))
		if response.Code != http.StatusOK {
			t.Fatalf("tree %s = %d %s", body, response.Code, response.Body.String())
		}
	}
	postTree(`{"action":"add","name":"Work"}`)
	postTree(`{"action":"move","id":"` + chat.ID + `","folder":"Work"}`)
	if _, err := server.projector.Snapshot(writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	state := httptest.NewRecorder()
	server.state(state, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	var stateBody struct {
		Folders  []string                       `json:"folders"`
		Sessions map[string]projection.Snapshot `json:"sessions"`
	}
	if err := json.Unmarshal(state.Body.Bytes(), &stateBody); err != nil || len(stateBody.Folders) != 1 || stateBody.Folders[0] != "Work" || stateBody.Sessions[chat.ID].Folder != "Work" || stateBody.Sessions[chat.ID].LastActivity != "" {
		t.Fatalf("page state chat list=%+v (%v)", stateBody, err)
	}

	device := &recordingDevice{}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	defer func() { stop(); <-done }()
	go func() { server.streamUnitsToDevice(ctx, device); close(done) }()
	joined := device.waitFor(t, "the folder and no invented activity in the joined chat", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		return unit["kind"] == "snapshot" && unit["session_id"] == chat.ID && data["folder"] == "Work" && data["last_activity"] == nil
	})
	if data := joined["data"].(map[string]any); data["workspace"] == "Work" {
		t.Fatal("folder was substituted for workspace")
	}
	device.waitFor(t, "the joined folder list", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		payload, _ := data["data"].(map[string]any)
		folders, _ := payload["folders"].([]any)
		return unit["kind"] == "event" && data["type"] == "chat.list.snapshot" && len(folders) == 1 && folders[0] == "Work"
	})

	renameStarted := time.Now()
	postTree(`{"action":"rename","path":"Work","name":"Projects"}`)
	device.waitFor(t, "the folder rename patch", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		payload, _ := data["data"].(map[string]any)
		return unit["kind"] == "event" && data["type"] == "chat.list.patch" && payload["operation"] == "rename" && payload["path"] == "Work" && payload["value"] == "Projects"
	})
	if elapsed := time.Since(renameStarted); elapsed >= 2*time.Second {
		t.Fatalf("folder rename patch took %s", elapsed)
	}
	postTree(`{"action":"add","name":"Later"}`)
	moveStarted := time.Now()
	postTree(`{"action":"move","id":"` + chat.ID + `","folder":"Later"}`)
	device.waitFor(t, "the chat move patch", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		payload, _ := data["data"].(map[string]any)
		return unit["kind"] == "event" && data["type"] == "chat.list.patch" && payload["operation"] == "move" && payload["session_id"] == chat.ID && payload["folder"] == "Later"
	})
	if elapsed := time.Since(moveStarted); elapsed >= 2*time.Second {
		t.Fatalf("chat move patch took %s", elapsed)
	}
	server.bus.Publish(events.New(events.MessageAppended, chat.ID, "", map[string]any{"message": map[string]any{"id": "newest", "role": "user", "content": "newest activity"}}))
	device.waitFor(t, "the newest-activity list patch", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		payload, _ := data["data"].(map[string]any)
		return unit["kind"] == "event" && data["type"] == "chat.list.patch" && payload["operation"] == "activity" && payload["session_id"] == chat.ID && payload["last_activity"] != ""
	})
}

func TestDesktopPinLeavesPhoneChatListBytesUnchanged2qz(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	chat, err := registry.Create("phone-stable", server.ConfigSnapshot().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = server.projector.Snapshot(writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	phoneBytes := func() []byte {
		sessions := server.projector.CurrentSnapshot()
		server.decorateChatList(sessions)
		body, marshalErr := json.Marshal(server.firstScreenSessions(sessions, "-"))
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		return body
	}
	before := phoneBytes()
	response := httptest.NewRecorder()
	server.chatTree(response, httptest.NewRequest(http.MethodPost, "/api/chats/tree", strings.NewReader(`{"action":"pin","id":"`+chat.ID+`","pinned":true}`)))
	if response.Code != http.StatusOK {
		t.Fatalf("pin = %d %s", response.Code, response.Body.String())
	}
	if after := phoneBytes(); !bytes.Equal(before, after) {
		t.Fatalf("phone bytes changed after desktop pin\nbefore=%s\nafter=%s", before, after)
	}
}

func TestFirstScreenKeepsTurnActivityWhenHistoryIsOmitted(t *testing.T) {
	turn := events.New(events.MessageAppended, "retained", "run", events.MessageAppendData{
		Message: events.Message{Role: "user", Content: "Fixture turn"},
	})
	progress := events.New(events.ModelDelta, "retained", "run", nil)
	sessions := map[string]projection.Snapshot{
		"retained": {ID: "retained", Timeline: []events.Event{turn, progress}},
	}
	row := (&Server{}).desktopFirstScreenSessions(sessions, "-")["retained"]
	if row.LastActivity != turn.TS || row.Timeline != nil {
		t.Fatalf("list row = activity %q, timeline %v; want turn %q and no timeline", row.LastActivity, row.Timeline, turn.TS)
	}
}

func TestArchivedChatIsOmittedFromPhoneListWithoutChangingRowShape2xt(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	archived, _ := registry.Create("archived", server.ConfigSnapshot().DefaultAgentID(), "")
	kept, _ := registry.Create("kept", server.ConfigSnapshot().DefaultAgentID(), "")
	if _, err := server.projector.Snapshot(writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	rows := server.projector.CurrentSnapshot()
	server.decorateChatList(rows)
	server.chats.OmitArchived(rows)
	before, _ := json.Marshal(server.firstScreenSessions(rows, "-"))
	response := httptest.NewRecorder()
	server.chatTree(response, httptest.NewRequest(http.MethodPost, "/api/chats/tree", strings.NewReader(`{"action":"archive","id":"`+archived.ID+`"}`)))
	if response.Code != http.StatusOK {
		t.Fatalf("archive = %d %s", response.Code, response.Body.String())
	}
	rows = server.projector.CurrentSnapshot()
	server.decorateChatList(rows)
	server.chats.OmitArchived(rows)
	after, _ := json.Marshal(server.firstScreenSessions(rows, "-"))
	if bytes.Contains(after, []byte(archived.ID)) || !bytes.Contains(after, []byte(kept.ID)) {
		t.Fatalf("archived phone list = %s", after)
	}
	var beforeRows, afterRows map[string]map[string]any
	_ = json.Unmarshal(before, &beforeRows)
	_ = json.Unmarshal(after, &afterRows)
	delete(beforeRows, archived.ID)
	want, _ := json.Marshal(beforeRows)
	got, _ := json.Marshal(afterRows)
	if !bytes.Equal(want, got) {
		t.Fatalf("remaining phone row shape changed\nwant=%s\ngot=%s", want, got)
	}
}

func TestPhoneRenameAndDeleteUseTheDesktopHandlers2qk(t *testing.T) {
	server, _, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	created := dispatch(t, server, `{"v":1,"kind":"request","id":"new","route":"chat.create","body":{"label":"before"}}`)
	var body struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(created.Body, &body); err != nil || body.Session.ID == "" {
		t.Fatalf("create=%d %s (%v)", created.Status, created.Body, err)
	}
	device := &recordingDevice{}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	defer func() { stop(); <-done }()
	go func() { server.streamUnitsToDevice(ctx, device); close(done) }()
	device.waitFor(t, "the chat before phone mutation", func(unit map[string]any) bool {
		return unit["kind"] == "snapshot" && unit["session_id"] == body.Session.ID
	})
	rename := dispatch(t, server, `{"v":1,"kind":"request","id":"rename","route":"chat.rename","body":{"session_id":"`+body.Session.ID+`","label":"after"}}`)
	item, found := server.registry.Get(body.Session.ID)
	if rename.Status != http.StatusOK || !found || item.Snapshot().Label != "after" {
		t.Fatalf("rename=%d %s found=%v", rename.Status, rename.Body, found)
	}
	device.waitFor(t, "the ordinary rename projection patch", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		return unit["kind"] == "patch" && data["session_id"] == body.Session.ID && strings.Contains(fmt.Sprint(data["operations"]), "/label")
	})
	deleted := dispatch(t, server, `{"v":1,"kind":"request","id":"delete","route":"chat.delete","body":{"session_id":"`+body.Session.ID+`"}}`)
	if deleted.Status != http.StatusOK {
		t.Fatalf("delete=%d %s", deleted.Status, deleted.Body)
	}
	if _, found := server.registry.Get(body.Session.ID); found {
		t.Fatal("phone delete left the chat in the desktop registry")
	}
	device.waitFor(t, "the ordinary chat.deleted event", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		return unit["kind"] == "event" && data["type"] == events.ChatDeleted && strings.Contains(fmt.Sprint(data["data"]), body.Session.ID)
	})
	for _, route := range []string{"chat.folder.create", "chat.folder.rename", "chat.folder.delete", "config"} {
		response := dispatch(t, server, `{"v":1,"kind":"request","id":"no-`+route+`","route":"`+route+`","body":{}}`)
		if response.Status != http.StatusNotImplemented {
			t.Errorf("route %q = %d, want 501", route, response.Status)
		}
	}
}

func TestPairedChatParityUsesTheExistingHandlers(t *testing.T) {
	server, registry, writers, _, _, root := consoleServer(t)
	defer writers.Close()
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	item, err := registry.Create("Parities", server.ConfigSnapshot().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.projector.Snapshot(writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	sequence := 0
	send := func(route string, body any, want int) appResponseUnit {
		t.Helper()
		sequence++
		encoded, _ := json.Marshal(body)
		answer := dispatch(t, server, fmt.Sprintf(`{"v":1,"kind":"request","id":"parity-%d","route":%q,"body":%s}`, sequence, route, encoded))
		if answer.Status != want {
			t.Errorf("%s = %d, want %d; %s", route, answer.Status, want, answer.Body)
		}
		return answer
	}
	runner := agent.NewRunner(server.bus, tools.New(), nil, server.Connection, server.ConfigSnapshot)
	server.SetRuntime(nil, runner, nil)
	cards, unsubscribe := server.bus.Subscribe()
	defer unsubscribe()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	checkCard := func(callID, decision, answer, want string, wait func() (string, error)) {
		t.Helper()
		result := make(chan string, 1)
		go func() {
			value, err := wait()
			if err != nil {
				result <- err.Error()
				return
			}
			result <- value
		}()
		for {
			select {
			case event := <-cards:
				if event.Type != events.ApprovalRequired {
					continue
				}
				send("approve", map[string]string{"session_id": item.ID, "call_id": callID, "decision": decision, "answer": answer}, 200)
				if got := <-result; got != want {
					t.Errorf("approval result = %q, want %q", got, want)
				}
				return
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	checkCard("question", "answered", "One", "One", func() (string, error) {
		return runner.Gate().WaitQuestion(ctx, item, "r1", "question", "Which example?", []string{"One", "Two"})
	})
	checkCard("outside", "folder", "", "folder", func() (string, error) {
		return runner.Gate().WaitBoundaryDecision(ctx, item, "r1", "outside", "shell.operator_override", map[string]any{"outside_folders": []string{"fixture"}})
	})
	send("approve", map[string]string{"session_id": item.ID, "call_id": "outside", "decision": "operator_mode"}, 400)
	item.SetRun(session.RunState{Status: "idle"})
	id := map[string]string{"session_id": item.ID}
	send("chat.close", id, 200)
	if !item.IsClosed() {
		t.Error("the phone did not close the chat")
	}
	send("chat.reopen", id, 200)
	if item.IsClosed() {
		t.Error("the phone did not reopen the chat")
	}
	send("chat.archive", id, 200)
	if !server.chats.ArchivedIDs()[item.ID] {
		t.Error("the phone did not archive the chat")
	}
	archived := send("chat.archived", map[string]any{}, 200)
	if !bytes.Contains(archived.Body, []byte("Parities")) || bytes.Contains(archived.Body, []byte(`"root"`)) {
		t.Errorf("archived answer = %s", archived.Body)
	}
	send("chat.unarchive", id, 200)
	if server.chats.ArchivedIDs()[item.ID] {
		t.Error("the phone did not restore the archive")
	}
	server.bus.Publish(events.New(events.MessageAppended, item.ID, "r1", map[string]any{"message": events.Message{ID: "m1", Role: "user", Content: "fixture search"}}))
	search := send("chat.search", map[string]string{"query": "fixture search"}, 200)
	if !bytes.Contains(search.Body, []byte("fixture search")) {
		t.Errorf("search answer = %s", search.Body)
	}
	upload := send("chat.attachment.upload", map[string]string{"session_id": item.ID, "name": "note.txt", "content": "Zml4dHVyZQ"}, 200)
	if !bytes.Contains(upload.Body, []byte(`"sha256"`)) {
		t.Errorf("upload answer = %s", upload.Body)
	}
	send("chat.attachment.upload", map[string]string{"session_id": item.ID, "name": "../note.txt", "content": "Zml4dHVyZQ"}, 400)

	output := filepath.Join(root, "exchange")
	if err := os.MkdirAll(output, 0o700); err != nil {
		t.Fatal(err)
	}
	server.cfg.Deliver.ExchangeFolder = output
	data := []byte("fixture")
	if err := os.WriteFile(filepath.Join(output, "note.txt"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	server.bus.Publish(events.New(events.FilesDelivered, item.ID, "r1", delivery.Result{ExchangeFolder: output, Items: []delivery.Item{
		{ExchangePath: "note.txt", Status: "copied", Bytes: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))},
	}}))
	file := send("chat.file", map[string]any{"session_id": item.ID, "run_id": "r1", "item": 0}, 200)
	if !bytes.Contains(file.Body, []byte("Zml4dHVyZQ")) {
		t.Errorf("file answer = %s", file.Body)
	}
	chunk := send("chat.file", map[string]any{"session_id": item.ID, "run_id": "r1", "item": 0, "offset": 0}, 200)
	if !bytes.Contains(chunk.Body, []byte("Zml4dHVyZQ")) {
		t.Errorf("chunk response = %s", chunk.Body)
	}
	cfg := server.ConfigSnapshot()
	cfg.Deliver.Mode = config.DeliverModeBoth
	manager := delivery.New(server.bus, testdelivery.Guard(t, func() config.Config { return cfg }))
	if err := os.WriteFile(filepath.Join(item.Workspace, "new.txt"), data, 0600); err != nil {
		t.Fatal(err)
	}
	fresh := manager.Deliver(item, "finished-run", []delivery.Source{{Path: "new.txt"}})
	if len(fresh.Items) != 1 || fresh.Items[0].ExchangePath != "new.txt" {
		t.Fatalf("finished delivery %+v", fresh)
	}
	send("chat.archive", id, 200)
	var folder string
	for _, row := range registry.ListEntries() {
		if row.ID == item.ID {
			folder = finishedGroup(row)
		}
	}
	listed, _, listErr := server.finishedPage(fresh.ExchangeFolder, "device-1", folder, 0, "")
	if listErr != nil || len(listed.Items) != 1 || !listed.Items[0].Archived {
		t.Fatalf("archived files %+v %v", listed, listErr)
	}
	if b, err := os.ReadFile(fresh.Items[0].DeliveredPath); err != nil || !bytes.Equal(b, data) {
		t.Fatal("archiving changed the finished copy", err)
	}
	send("chat.unarchive", id, 200)
	for _, run := range []string{"r1", "finished-run"} {
		got := send("chat.file", map[string]any{"session_id": item.ID, "run_id": run, "item": 0}, 200)
		if !bytes.Contains(got.Body, []byte("Zml4dHVyZQ")) {
			t.Fatalf("phone %s: %s", run, got.Body)
		}
	}
	part := send("chat.attachment.upload", map[string]any{"session_id": item.ID, "name": "chunk.txt", "bytes": 7, "offset": 0, "content": "Zml4"}, 202)
	final := send("chat.attachment.upload", map[string]any{"session_id": item.ID, "name": "chunk.txt", "bytes": 7, "offset": 3, "transfer": part.ID, "content": "dHVyZQ"}, 200)
	if !bytes.Contains(final.Body, []byte("chunk.txt")) {
		t.Errorf("chunk receipt = %s", final.Body)
	}
	other, err := registry.Create("Other", server.ConfigSnapshot().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	send("chat.file", map[string]any{"session_id": other.ID, "run_id": "r1", "item": 0}, 404)
	const mirror = "fixture-mirror"
	send("chat.mirror", map[string]any{"chat_id": mirror, "origin": "phone", "owner": "phone", "seq": 1,
		"event": mirroredEvent(mirror, events.SessionCreated, map[string]any{"session": mirroredSeed(t, server, mirror)})}, 200)
	send("chat.mirror", map[string]any{"chat_id": mirror, "origin": "phone", "owner": "phone", "seq": 2,
		"event": map[string]any{"type": events.FilesDelivered, "run_id": "r1", "data": delivery.Result{ExchangeFolder: output, Items: []delivery.Item{
			{ExchangePath: "note.txt", Status: "copied", Bytes: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))},
		}}}}, 200)
	send("chat.file", map[string]any{"session_id": mirror, "run_id": "r1", "item": 0}, 404)
	server.bus.Publish(events.New(events.FilesDelivered, item.ID, "oversize", delivery.Result{ExchangeFolder: output, Items: []delivery.Item{
		{ExchangePath: "note.txt", Status: "copied", Bytes: phoneFileLimit + 1},
	}}))
	send("chat.file", map[string]any{"session_id": item.ID, "run_id": "oversize", "item": 0}, 413)
	server.bus.Publish(events.New(events.FilesDelivered, item.ID, "over-transfer-limit", delivery.Result{ExchangeFolder: output, Items: []delivery.Item{
		{ExchangePath: "absent.txt", Status: "copied", Bytes: 500_000_001},
	}}))
	for _, answer := range []appResponseUnit{
		send("chat.file", map[string]any{"session_id": item.ID, "run_id": "over-transfer-limit", "item": 0}, 413),
		send("chat.attachment.upload", map[string]any{"session_id": item.ID, "name": "note.txt", "bytes": 500_000_001}, 413),
	} {
		if string(answer.Body) != `{"error":"file_too_large"}` {
			t.Errorf("oversize response = %s", answer.Body)
		}
	}
	if err := os.WriteFile(filepath.Join(output, "note.txt"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	send("chat.file", map[string]any{"session_id": item.ID, "run_id": "r1", "item": 0}, 404)
	send("chat.file", map[string]any{"session_id": item.ID, "run_id": "r1", "item": 0, "path": "note.txt"}, 400)
	for _, route := range []string{"config", "updates", "shell-credential", "service-account", "hardening", "workspaces", "standing-grants", "chat.folder.create", "operator-context"} {
		send(route, map[string]any{}, 501)
	}
	send("chat.delete.all", map[string]bool{"confirm": false}, 400)
	send("chat.delete.all", map[string]bool{"confirm": true}, 200)
	if _, found := registry.Get(item.ID); found {
		t.Error("the phone did not delete the fixture")
	}
}

func TestPhoneCanOpenRetainedChatBeforeAnyProjectionIsLoaded(t *testing.T) {
	server := measuredServer(t, 3, 5)
	selected := "chat-1"
	want := server.projector.CurrentSnapshot()[selected]
	request := 0
	open := func(route, id string) appResponseUnit {
		request++
		return dispatch(t, server, fmt.Sprintf(`{"v":1,"kind":"request","id":"read-%d","route":%q,"body":{"session_id":%q}}`, request, route, id))
	}
	for _, route := range []string{"resync", "chat.open"} {
		t.Run(route, func(t *testing.T) {
			server.SetProjection(projection.NewStore(), server.writers)
			answer := open(route, selected)
			var payload struct {
				Sessions map[string]projection.Snapshot
				Snapshot projection.Snapshot
			}
			if err := json.Unmarshal(answer.Body, &payload); err != nil {
				t.Fatal(err)
			}
			chat := payload.Snapshot
			if route == "resync" {
				chat = payload.Sessions[selected]
			}
			if answer.Status != http.StatusOK || chat.ID != selected || len(chat.Chat) != len(want.Chat) || len(chat.Messages) != len(want.Messages) {
				t.Errorf("status=%d session keys=%v selected=%q chat rows=%d body keys=%v", answer.Status, slices.Sorted(maps.Keys(payload.Sessions)), chat.ID, len(chat.Chat), jsonObjectKeys(answer.Body))
			}
			if got := server.projector.CurrentList("-"); len(got) > 1 {
				t.Errorf("opening one chat initialized %d", len(got))
			}
		})
	}
	if _, err := server.writers.DeleteSession(selected); err != nil {
		t.Fatal(err)
	}
	server.projector.Delete(selected)
	for _, id := range []string{selected, "unknown"} {
		if got := open("chat.open", id); got.Status != http.StatusNotFound {
			t.Errorf("chat.open(%s) status = %d, want 404", id, got.Status)
		}
		if got := open("resync", id); got.Status != http.StatusOK || strings.Contains(string(got.Body), `"`+id+`":`) {
			t.Errorf("resync(%s) status = %d, or an absent chat was returned", id, got.Status)
		}
	}
}

func jsonObjectKeys(body []byte) []string {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(body, &fields)
	return slices.Sorted(maps.Keys(fields))
}

func TestChatOpenAnswersOnlyWhatThePhoneLacks2rf(t *testing.T) {
	server := measuredServer(t, 1, 100)
	before := server.projector.CurrentSnapshot()["chat-0"]
	for index := 0; index < 10; index++ {
		server.bus.Publish(events.New(events.SessionRenamed, "chat-0", "run", map[string]any{"label": fmt.Sprintf("tail-%d", index)}))
	}
	open := func(id string, body any) appResponseUnit {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return dispatch(t, server, `{"v":1,"kind":"request","id":"`+id+`","route":"chat.open","body":`+string(encoded)+`}`)
	}
	decode := func(answer appResponseUnit) map[string]json.RawMessage {
		if answer.Status != http.StatusOK {
			t.Fatalf("chat.open = %d %s", answer.Status, answer.Body)
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(answer.Body, &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	if body := decode(open("open-page", map[string]any{"session_id": "chat-0"})); len(body["snapshot"]) == 0 || len(body["patches"]) != 0 {
		t.Fatalf("no-have answer = %s", open("open-page-again", map[string]any{"session_id": "chat-0"}).Body)
	}
	current := server.projector.CurrentSnapshot()["chat-0"]
	if body := decode(open("current", map[string]any{"session_id": "chat-0", "have": current.Cursor})); string(body["patches"]) != "[]" {
		t.Fatalf("current cursor answer = %s", body["patches"])
	}
	tail := decode(open("tail", map[string]any{"session_id": "chat-0", "have": before.Cursor}))
	var patches []projection.Patch
	if err := json.Unmarshal(tail["patches"], &patches); err != nil || len(patches) != 10 {
		t.Fatalf("ten-event tail = %d patches (%v): %s", len(patches), err, tail["patches"])
	}
	applied, expected, err := projection.ProjectTailPatches(server.writers.SessionCursors()["chat-0"].Path, before.Cursor.Offset, before)
	if err != nil || !reflect.DeepEqual(patches, expected) || !reflect.DeepEqual(applied, current) {
		t.Fatalf("phone-applied tail differs from the PC snapshot: %v", err)
	}
	if body := decode(open("wrong-generation", map[string]any{"session_id": "chat-0", "have": projection.Cursor{Generation: "other", Offset: before.Cursor.Offset}})); len(body["snapshot"]) == 0 {
		t.Fatalf("wrong generation answer = %v", body)
	}
	if body := decode(open("ahead", map[string]any{"session_id": "chat-0", "have": projection.Cursor{Generation: current.Cursor.Generation, Offset: current.Cursor.Offset + 1}})); len(body["snapshot"]) == 0 {
		t.Fatalf("ahead answer = %v", body)
	}
	for index := 0; index < 100; index++ {
		server.bus.Publish(events.New(events.MessageAppended, "chat-0", "run", map[string]any{"message": map[string]any{
			"id": fmt.Sprintf("far-%d", index), "role": "assistant", "content": strings.Repeat("far", 40),
		}}))
	}
	if body := decode(open("far", map[string]any{"session_id": "chat-0", "have": before.Cursor})); len(body["snapshot"]) == 0 {
		t.Fatalf("large tail did not choose the smaller snapshot: %v", body)
	}
	preRestart := server.projector.CurrentSnapshot()["chat-0"].Cursor
	restarted := projection.NewStore()
	if _, err := restarted.Snapshot(server.writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	server.SetProjection(restarted, server.writers)
	if body := decode(open("restart", map[string]any{"session_id": "chat-0", "have": preRestart})); string(body["patches"]) != "[]" {
		t.Fatalf("pre-restart cursor answer = %s", body["patches"])
	}
}

// A cold load has already checked the journal boundary. An equal phone cursor
// needs no second read of that journal.
func TestColdChatOpenMatchingCursor3bc(t *testing.T) {
	server, _, writers, _, _, root := consoleServer(t)
	defer writers.Close()
	cursor := projection.Cursor{Generation: "cold.jsonl", Offset: 123}
	server.projector.SeedChatList(projection.Snapshot{ID: "cold"}, func() (projection.Snapshot, error) {
		return projection.Snapshot{ID: "cold", Cursor: cursor, LogPath: filepath.Join(root, "not-read-again.jsonl")}, nil
	})
	response := dispatch(t, server, `{"v":1,"kind":"request","id":"cold","route":"chat.open","body":{"session_id":"cold","have":{"generation":"cold.jsonl","offset":123}}}`)
	var body struct {
		Patches []projection.Patch `json:"patches"`
		Cursor  projection.Cursor  `json:"cursor"`
	}
	if err := json.Unmarshal(response.Body, &body); err != nil || response.Status != http.StatusOK || body.Patches == nil || len(body.Patches) != 0 || body.Cursor != cursor {
		t.Fatalf("matching cursor did not return empty patches: %d %s", response.Status, response.Body)
	}
}

func TestPairedChatOpenKeepsInterleavedActivityInJournalOrder(t *testing.T) {
	server := measuredServer(t, 2, 0)
	ids := []string{"chat-0", "chat-1"}
	before := server.projector.CurrentSnapshot()
	for turn := 1; turn <= 2; turn++ {
		for _, id := range ids {
			run := fmt.Sprintf("%s-run-%d", id, turn)
			server.bus.Publish(events.New(events.MessageAppended, id, run, map[string]any{"message": events.Message{ID: run + "-task", Role: "user", Content: "Fixture task"}}))
		}
		for step := 0; step < 53; step++ {
			for _, id := range ids {
				run := fmt.Sprintf("%s-run-%d", id, turn)
				call := fmt.Sprintf("%s-step-%d", run, step)
				server.bus.Publish(events.New(events.ToolCallEvent, id, run, map[string]any{"call_id": call, "name": "read_file", "args": map[string]any{"path": "fixture.txt"}}))
				server.bus.Publish(events.New(events.ToolResult, id, run, map[string]any{"call_id": call, "name": "read_file", "ok": true, "preview": "Fixture result", "ms": 1}))
				if turn == 2 && step == 36 {
					data := map[string]any{"kind": "fresh", "before": 24000, "after": 6000}
					if id == "chat-1" {
						data["fallback_reason"], data["after"] = "refusal", 24000
					}
					server.bus.Publish(events.New(events.Compaction, id, run, data))
				}
			}
		}
	}

	type replay struct {
		Initial  projection.Snapshot `json:"initial"`
		Patches  []projection.Patch  `json:"patches"`
		Reopened projection.Snapshot `json:"reopened"`
	}
	fixture := make(map[string]replay, len(ids))
	for _, id := range ids {
		current := server.projector.CurrentSnapshot()[id]
		path := server.writers.SessionCursors()[id].Path
		retained, patches, err := projection.ProjectTailPatches(path, before[id].Cursor.Offset, before[id])
		retainedJSON, _ := json.Marshal(retained.Chat)
		liveJSON, _ := json.Marshal(current.Chat)
		if err != nil || !bytes.Equal(retainedJSON, liveJSON) || retained.Cursor != current.Cursor {
			t.Fatalf("%s retained order differs from live order: entries %d/%d, cursor %v/%v, error %v", id, len(retained.Chat), len(current.Chat), retained.Cursor, current.Cursor, err)
		}
		request := fmt.Sprintf(`{"v":1,"kind":"request","id":%q,"route":"chat.open","body":{"session_id":%q}}`, "open-"+id, id)
		answer := dispatch(t, server, request)
		var body struct{ Snapshot projection.Snapshot }
		if err := json.Unmarshal(answer.Body, &body); answer.Status != http.StatusOK || err != nil {
			t.Fatalf("%s paired open: %d %v", id, answer.Status, err)
		}
		opened := body.Snapshot
		found := 0
		for i, entry := range opened.Chat {
			if entry.Event == nil || entry.Event.Type != events.Compaction {
				continue
			}
			found++
			if i == 0 || i+1 == len(opened.Chat) {
				t.Fatalf("%s compaction index %d at edge of %d paired entries", id, i, len(opened.Chat))
			}
			if !strings.HasSuffix(opened.Chat[i-1].CallID, "-step-36") || !strings.HasSuffix(opened.Chat[i+1].CallID, "-step-37") || entry.RunID != id+"-run-2" {
				t.Fatalf("%s compaction run %q follows %q and precedes %q", id, entry.RunID, opened.Chat[i-1].CallID, opened.Chat[i+1].CallID)
			}
			data, ok := entry.Event.Data.(map[string]any)
			if !ok || (data["fallback_reason"] == "refusal") != (id == "chat-1") {
				t.Fatalf("%s compaction lost its outcome", id)
			}
		}
		if found != 1 || opened.Cursor != current.Cursor {
			t.Fatalf("%s paired open has %d notices and cursor %v", id, found, opened.Cursor)
		}
		fixture[id] = replay{before[id], patches, opened}
	}
	if path := os.Getenv("AGENTB_PAIRED_REPLAY_EVIDENCE"); path != "" {
		data, err := json.Marshal(fixture)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestChatOpenMakesOnlyThatChatLive2rf(t *testing.T) {
	server := measuredServer(t, 2, 100)
	live, device := newPhoneStreamState(), &recordingDevice{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { server.streamUnitsToDeviceOpening(ctx, device, nil, live); close(done) }()
	defer func() { cancel(); <-done }()
	device.waitFor(t, "the second chat join", func(unit map[string]any) bool { return unit["kind"] == "snapshot" && unit["session_id"] == "chat-1" })
	answer := server.dispatchAppMessage("device-1", []byte(`{"v":1,"kind":"request","id":"open","route":"chat.open","body":{"session_id":"chat-1"}}`), live)
	if !live.preparedAnswer() {
		t.Fatalf("open answer = %s", answer)
	}
	live.activate()
	device.mu.Lock()
	device.units = nil
	device.mu.Unlock()
	server.bus.Publish(events.New(events.RunStarted, "chat-0", "busy", map[string]any{"run_id": "busy"}))
	for index := 0; index < 60; index++ {
		server.bus.Publish(events.New(events.MessageAppended, "chat-0", "busy", map[string]any{"message": map[string]any{
			"id": fmt.Sprintf("busy-%d", index), "role": "assistant", "content": "busy transcript must not cross",
		}}))
	}
	device.waitFor(t, "the busy chat row state", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		payload, _ := data["data"].(map[string]any)
		row, _ := payload["session"].(map[string]any)
		run, _ := row["run"].(map[string]any)
		return data["type"] == events.ChatListPatch && payload["operation"] == "upsert" && row["id"] == "chat-0" && run["status"] == "running"
	})
	time.Sleep(100 * time.Millisecond)
	device.mu.Lock()
	afterBytes := 0
	for _, unit := range device.units {
		encoded, _ := appCanonical(unit)
		afterBytes += len(encoded)
		data, _ := unit["data"].(map[string]any)
		if unit["kind"] == "patch" && data["session_id"] == "chat-0" {
			device.mu.Unlock()
			t.Fatal("the unopened busy chat sent transcript patches")
		}
	}
	device.mu.Unlock()
	t.Logf("2rf ten-minute stand-in after chat.open: %d bytes (before 999521)", afterBytes)
	server.bus.Publish(events.New(events.MessageAppended, "chat-1", "open", map[string]any{"message": map[string]any{"id": "open-1", "role": "assistant", "content": "open chat"}}))
	device.waitFor(t, "the opened chat patch", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		return unit["kind"] == "patch" && data["session_id"] == "chat-1"
	})
	server.dispatchAppMessage("device-1", []byte(`{"v":1,"kind":"request","id":"none","route":"chat.open","body":{"session_id":""}}`), live)
	live.activate()
	device.mu.Lock()
	device.units = nil
	device.mu.Unlock()
	server.bus.Publish(events.New(events.MessageAppended, "chat-1", "open", map[string]any{"message": map[string]any{"id": "none-1", "role": "assistant", "content": "none"}}))
	time.Sleep(100 * time.Millisecond)
	device.mu.Lock()
	defer device.mu.Unlock()
	for _, unit := range device.units {
		if unit["kind"] == "patch" {
			t.Fatal("chat.open with an empty session left a live chat")
		}
	}
}

func TestAChangeLandingDuringChatOpenIsSentOnce2rf(t *testing.T) {
	live := newPhoneStreamState()
	epoch := live.begin("chat-1")
	patch := projection.Patch{SessionID: "chat-1", PreviousCursor: projection.Cursor{Generation: "one", Offset: 1}, Cursor: projection.Cursor{Generation: "one", Offset: 2}}
	result := make(chan bool, 1)
	go func() { result <- live.accept(patch) }()
	live.prepare(epoch, patch.PreviousCursor)
	live.activate()
	deliveries := 0
	if <-result {
		deliveries++
	}
	for _, ready := range live.release() {
		if ready.Cursor != patch.Cursor || ready.SessionID != patch.SessionID {
			t.Fatalf("released a different patch: %+v", ready)
		}
		deliveries++
	}
	if deliveries != 1 || live.accept(patch) {
		t.Fatal("the patch concurrent with chat.open was missed or accepted twice")
	}
	if !newPhoneStreamState().accept(patch) {
		t.Fatal("a released phone no longer receives the legacy patch stream")
	}
}

func TestRunningChatAnswerPrecedesThreeHundredPatches2vc(t *testing.T) {
	for _, route := range []string{"resync", "chat.open"} {
		t.Run(route, func(t *testing.T) {
			server := measuredServer(t, 1, 1)
			live, device := newPhoneStreamState(), &recordingDevice{}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { server.streamUnitsToDeviceOpening(ctx, device, nil, live); close(done) }()
			defer func() { cancel(); <-done }()
			device.waitFor(t, "the initial snapshot", func(unit map[string]any) bool { return unit["kind"] == "snapshot" && unit["session_id"] == "chat-0" })
			device.mu.Lock()
			device.units = nil
			device.mu.Unlock()

			request := fmt.Sprintf(`{"v":1,"kind":"request","id":"open","route":%q,"body":{"session_id":"chat-0"}}`, route)
			answer := server.dispatchAppMessage("device-1", []byte(request), live)
			for index := 0; index < 300; index++ {
				server.bus.Publish(events.New(events.SessionRenamed, "chat-0", "run", map[string]any{"label": fmt.Sprintf("live-%03d", index)}))
				time.Sleep(2 * time.Millisecond)
			}
			if err := device.Deliver(answer); err != nil {
				t.Fatal(err)
			}
			live.activate()
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				device.mu.Lock()
				patches := 0
				for _, unit := range device.units {
					if unit["kind"] == "patch" {
						patches++
					}
				}
				device.mu.Unlock()
				if patches == 300 {
					break
				}
			}
			device.mu.Lock()
			defer device.mu.Unlock()
			seenAnswer, patches := false, 0
			var expectedCursor map[string]any
			for _, unit := range device.units {
				if unit["kind"] == "response" {
					seenAnswer = true
					body, _ := unit["body"].(map[string]any)
					if route == "resync" {
						sessions, _ := body["sessions"].(map[string]any)
						chat, _ := sessions["chat-0"].(map[string]any)
						expectedCursor, _ = chat["cursor"].(map[string]any)
					} else {
						snapshot, _ := body["snapshot"].(map[string]any)
						expectedCursor, _ = snapshot["cursor"].(map[string]any)
					}
				}
				if unit["kind"] == "patch" {
					if !seenAnswer {
						t.Fatal("a running-chat patch arrived before its answer")
					}
					data, _ := unit["data"].(map[string]any)
					if previous, _ := data["previous_cursor"].(map[string]any); !reflect.DeepEqual(previous, expectedCursor) {
						t.Fatalf("patch %d has a cursor gap: previous=%v want=%v", patches+1, previous, expectedCursor)
					}
					expectedCursor, _ = data["cursor"].(map[string]any)
					patches++
				}
			}
			if patches != 300 {
				t.Fatalf("after the answer: %d patches, want 300", patches)
			}
		})
	}
}

func TestIdleChatOpenBytesAndDeliveryFailure2vc(t *testing.T) {
	server := measuredServer(t, 1, 1)
	request := []byte(`{"v":1,"kind":"request","id":"idle","route":"chat.open","body":{"session_id":"chat-0"}}`)
	want := server.dispatchAppMessage("device-1", request, nil)
	for index := 0; index < 5; index++ {
		live := newPhoneStreamState()
		got := server.dispatchAppMessage("device-1", request, live)
		if !bytes.Equal(got, want) {
			t.Fatalf("idle open %d changed its response bytes", index+1)
		}
		failure := errors.New("transport closed while sending")
		returned := deliverPhoneAnswer(deviceSinkFunc(func([]byte) error { return failure }), server, "idle", got, live)
		var response appResponseUnit
		if json.Unmarshal(returned, &response) != nil || response.Status != http.StatusServiceUnavailable || !strings.Contains(string(response.Body), failure.Error()) {
			t.Fatalf("failed delivery answer = %s", returned)
		}
	}
}

type deviceSinkFunc func([]byte) error

func (fn deviceSinkFunc) Deliver(unit []byte) error { return fn(unit) }

func TestChatNameDoesNotWaitForItsStoredFolder2sn(t *testing.T) {
	server, _, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	created := dispatch(t, server, `{"v":1,"kind":"request","id":"new","route":"chat.create","body":{"label":"before"}}`)
	var body struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(created.Body, &body); err != nil || body.Session.ID == "" {
		t.Fatalf("create=%d %s (%v)", created.Status, created.Body, err)
	}
	item, found := server.registry.Get(body.Session.ID)
	if !found || !item.Snapshot().Scratch {
		t.Fatalf("created chat is not stored: found=%v", found)
	}
	if err := os.RemoveAll(item.Workspace); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/sessions/"+body.Session.ID, strings.NewReader(`{"label":"after"}`))
	request.Header.Set("Content-Type", "application/json")
	server.session(response, request)
	if response.Code != http.StatusOK || item.Snapshot().Label != "after" {
		t.Fatalf("rename=%d %s label=%q", response.Code, response.Body.String(), item.Snapshot().Label)
	}
}

// A route this desktop does not publish is 501, and a device cannot compose a path.
func TestAnUnpublishedRouteIsNotImplementedAndAPathCannotBeComposed2kq(t *testing.T) {
	server := dispatchServer(t)
	for _, route := range []string{"sessions.delete", "config", "../api/config", "tools"} {
		response := dispatch(t, server, `{"v":1,"kind":"request","id":"dd","route":"`+route+`","body":{}}`)
		if response.Status != 501 {
			t.Errorf("route %q = %d, want 501", route, response.Status)
		}
	}
	// The tool route carries a NAME, and a name that is a path is refused.
	for _, name := range []string{"../config", "shell/../../api/config", "a?b"} {
		response := dispatch(t, server, `{"v":1,"kind":"request","id":"ee","route":"tool","body":{"name":"`+name+`","session_id":"main","enabled":true}}`)
		if response.Status != 400 {
			t.Errorf("tool name %q = %d, want 400", name, response.Status)
		}
	}
}

// A malformed unit is answered rather than dropped: the phone is owed an answer for
// every id it sent.
func TestAMalformedUnitIsAnswered2kq(t *testing.T) {
	server := dispatchServer(t)
	for _, unit := range []string{
		`not json`,
		`{"v":2,"kind":"request","id":"ff","route":"state","body":{}}`,
		`{"v":1,"kind":"response","id":"ff","route":"state","body":{}}`,
		`{"v":1,"kind":"request","route":"state","body":{}}`,
	} {
		raw := server.DispatchAppMessage("device-1", []byte(unit))
		var response appResponseUnit
		if err := json.Unmarshal(raw, &response); err != nil {
			t.Fatalf("no answer for %q: %s", unit, raw)
		}
		if response.Status != 400 {
			t.Errorf("%q = %d, want 400", unit, response.Status)
		}
	}
}

// The transport carries no mutation token, and the dispatcher does not need one: the
// authority is the pairing. This is the assertion that the guard the browser needs is
// not silently being satisfied by something the phone sent.
func TestTheDispatcherCarriesNoMutationToken2kq(t *testing.T) {
	server := dispatchServer(t)
	source, err := os.ReadFile(filepath.Join("appmessage_dispatch.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(source), "mutation_token") || strings.Contains(string(source), "X-AgentB-Mutation-Token") {
		t.Fatal("the dispatcher carries a mutation token, which a device never learns")
	}
	// And a mutating route still works, which is the point: the pairing is the
	// authority, not a browser secret.
	response := dispatch(t, server, `{"v":1,"kind":"request","id":"gg","route":"chat.create","body":{"label":"paired"}}`)
	if response.Status != 200 && response.Status != 201 {
		t.Fatalf("a mutating route as the phone = %d %s", response.Status, response.Body)
	}
}

type appVector struct {
	Name    string          `json:"name"`
	Decoded json.RawMessage `json:"decoded"`
	Bytes   string          `json:"bytes"`
}

func loadAppVectors(t *testing.T) (file struct {
	Vectors []appVector `json:"vectors"`
	Split   struct {
		UnitMax    int         `json:"unit_max"`
		ChunkBytes int         `json:"chunk_bytes"`
		Unit       appVector   `json:"unit"`
		Parts      []appVector `json:"parts"`
	} `json:"split"`
}) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "appmessage", "testdata", "vectors-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	return file
}

// Item 2o7: the encoder that sends these units reproduces every committed vector
// byte for byte, splits the oversize one exactly as the vector does, and
// reassembles it by its digest; a split against any budget fits that budget.
func TestTheEncoderReproducesEveryVector2o7(t *testing.T) {
	file := loadAppVectors(t)
	for _, entry := range append(append([]appVector{}, file.Vectors...), file.Split.Unit) {
		var decoded any
		decoder := json.NewDecoder(bytes.NewReader(entry.Decoded))
		decoder.UseNumber()
		if err := decoder.Decode(&decoded); err != nil {
			t.Fatal(err)
		}
		if encoded, err := appCanonical(decoded); err != nil || string(encoded) != entry.Bytes {
			t.Errorf("%s: encoder gave %s (%v)", entry.Name, encoded, err)
		}
	}
	var first struct {
		UnitID string `json:"unit_id"`
	}
	_ = json.Unmarshal(file.Split.Parts[0].Decoded, &first)
	parts, err := appSplitWith([]byte(file.Split.Unit.Bytes), first.UnitID, file.Split.ChunkBytes)
	if err != nil || len(parts) != len(file.Split.Parts) {
		t.Fatalf("split gave %d parts (%v), the vector has %d", len(parts), err, len(file.Split.Parts))
	}
	for index, part := range parts {
		if string(part) != file.Split.Parts[index].Bytes {
			t.Errorf("part %d differs from the vector", index)
		}
	}
	if whole, err := appReassemble(parts); err != nil || string(whole) != file.Split.Unit.Bytes {
		t.Fatalf("reassembly: %v", err)
	}
	if _, err := appReassemble(parts[1:]); err == nil {
		t.Fatal("a missing part was not treated as a gap")
	}
	fresh, err := appSplit([]byte(file.Split.Unit.Bytes), file.Split.UnitMax)
	if err != nil || len(fresh) < 2 {
		t.Fatalf("split against the budget: %d parts, %v", len(fresh), err)
	}
	for index, part := range fresh {
		if len(part) > file.Split.UnitMax {
			t.Errorf("part %d is %d bytes, over %d", index, len(part), file.Split.UnitMax)
		}
	}
}

func TestProductPhoneCasesMatchVectors(t *testing.T) {
	const timestamp = "2026-11-29T12:00:00Z"
	type generatedVector struct {
		appVector
		ByteLength int    `json:"byte_length"`
		SHA256     string `json:"sha256"`
	}
	var generated []generatedVector
	add := func(name string, value any) {
		t.Helper()
		wire, err := appCanonical(value)
		if err != nil {
			t.Fatal(err)
		}
		generated = append(generated, generatedVector{
			appVector:  appVector{Name: name, Decoded: wire, Bytes: string(wire)},
			ByteLength: len(wire), SHA256: fmt.Sprintf("%x", sha256.Sum256(wire)),
		})
	}

	server := dispatchServer(t)
	cfg := server.ConfigSnapshot()
	cfg.Approval.Mode, cfg.Credentials.AskBeforeUse = config.ApprovalModeAll, true
	runner := agent.NewRunner(server.bus, tools.New(), nil, server.Connection, func() config.Config { return cfg })
	server.runner = runner
	gate := runner.Gate()
	stream, stop := server.bus.Subscribe()
	defer stop()
	item := &session.Session{ID: "s1"}
	card := func(task func(context.Context)) (events.Event, func()) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		done := make(chan struct{})
		cleanup := func() { cancel(); <-done }
		go func() { defer close(done); task(ctx) }()
		for {
			select {
			case event := <-stream:
				if event.Type == events.ApprovalRequired {
					event.TS, event.Seq = timestamp, 2
					return event, cleanup
				}
			case <-ctx.Done():
				cleanup()
				t.Fatal("approval card did not arrive")
			}
		}
	}
	credentialCard := func(ctx context.Context) {
		_ = gate.WaitCredential(ctx, item, "r1", "c1", credential.Entry{Name: "fixture", Kind: "api_key"}, "https://example.org", "call_service")
	}
	shellCard := func(ctx context.Context) {
		_, _ = gate.WaitBoundaryDecision(ctx, item, "r1", "c1", "shell.operator_override", map[string]any{"outside_folders": []string{"fixture"}})
	}
	cycleCard := func(ctx context.Context) {
		_, _ = gate.WaitCycleDecision(ctx, item, "r1", "c1", map[string]any{})
	}
	for _, example := range []struct {
		reason string
		wait   func(context.Context)
	}{
		{"approval", shellCard},
		{"answer", func(ctx context.Context) {
			_, _ = gate.WaitQuestion(ctx, item, "r1", "c1", "Which example?", []string{"One", "Two"})
		}},
		{"credential", credentialCard},
	} {
		required, closeCard := card(example.wait)
		closeCard()
		started := events.Event{Seq: 1, TS: timestamp, SessionID: "s1", RunID: "r1", Type: events.RunStarted, Data: map[string]any{"run_id": "r1"}}
		state, _, err := projection.Next(projection.Empty("s1"), projection.Record{Cursor: projection.Cursor{Generation: "fixture.events", Offset: 1}, Event: started})
		if err != nil {
			t.Fatal(err)
		}
		state, patch, err := projection.Next(state, projection.Record{Cursor: projection.Cursor{Generation: "fixture.events", Offset: 2}, Event: required})
		if err != nil || state.Run.PausedFor != example.reason {
			t.Fatalf("paused_for = %q, err = %v", state.Run.PausedFor, err)
		}
		add("paused-"+example.reason, map[string]any{"v": 1, "kind": "patch", "data": patch})
	}
	required, closeCard := card(shellCard)
	closeCard()
	required.TS = "2026-11-29T12:00:10Z"
	started := events.Event{Seq: 1, TS: timestamp, SessionID: "s1", RunID: "r1", Type: events.RunStarted, Data: map[string]any{"run_id": "r1", "work_clock": true}}
	state, _, err := projection.Next(projection.Empty("s1"), projection.Record{Cursor: projection.Cursor{Generation: "fixture.events", Offset: 1}, Event: started})
	if err != nil {
		t.Fatal(err)
	}
	state, patch, err := projection.Next(state, projection.Record{Cursor: projection.Cursor{Generation: "fixture.events", Offset: 2}, Event: required})
	if err != nil || state.Run.Status != "paused" || state.Run.PausedFor != "approval" || state.Activity.WorkedMS != 10000 {
		t.Fatalf("boundary pause: run=%+v worked=%d err=%v", state.Run, state.Activity.WorkedMS, err)
	}
	add("paused-boundary-approval", map[string]any{"v": 1, "kind": "patch", "data": patch})
	for _, example := range []struct {
		kind      string
		decisions []string
		wait      func(context.Context)
	}{
		{"tool", []string{"approve", "once", "run", "session", "folder", "operator_mode", "deny"}, shellCard},
		{"credential", []string{"session", "once", "deny"}, credentialCard},
		{"cycle", []string{"continue", "stop"}, cycleCard},
	} {
		for _, word := range example.decisions {
			item = &session.Session{ID: "s1"}
			required, closeCard := card(example.wait)
			callID := required.Data.(map[string]any)["call_id"].(string)
			err := gate.Decide("s1", callID, word)
			closeCard()
			// item 34w: run and operator_mode stay words of the wire, but no card
			// offers them, so the gate refuses them; the request shape is unchanged.
			if example.kind == "tool" && (word == "run" || word == "operator_mode") {
				if err == nil || !strings.Contains(err.Error(), "this card does not offer") {
					t.Fatalf("%s decision %s was accepted: %v", example.kind, word, err)
				}
			} else if err != nil {
				t.Fatalf("%s decision %s: %v", example.kind, word, err)
			}
			name := "approve-" + example.kind + "-" + word
			body, _ := json.Marshal(map[string]string{"session_id": "s1", "call_id": callID, "decision": word})
			add(name, appRequestUnit{V: 1, Kind: "request", ID: name, Route: "approve", Body: body})
		}
	}
	bad := dispatch(t, server, `{"v":1,"kind":"request","id":"bad-decision","route":"approve","body":{"session_id":"s1","call_id":"c1","decision":"allow"}}`)
	if bad.Status != http.StatusBadRequest || !strings.Contains(string(bad.Body), "decision must be approve, once, run, session, folder, operator_mode, or deny") {
		t.Fatalf("bad approval response = %d %s", bad.Status, bad.Body)
	}
	add("approve-refused-word", bad)

	workspace, exchange := t.TempDir(), t.TempDir()
	cfg.Deliver.Mode, cfg.Deliver.ExchangeFolder = config.DeliverModeFolder, exchange
	manager := delivery.New(server.bus, testdelivery.Guard(t, func() config.Config { return cfg }))
	if err := os.WriteFile(filepath.Join(workspace, "fixture.txt"), []byte("fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(workspace, "directory"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, example := range []struct {
		name    string
		sources []delivery.Source
	}{
		{"files-delivered-empty", nil},
		{"files-delivered-mixed", []delivery.Source{{Path: "fixture.txt"}, {Path: "directory"}}},
	} {
		result := manager.Deliver(&session.Session{ID: "s1", Workspace: workspace}, "r1", example.sources)
		if len(example.sources) == 0 {
			// Older journals carry this shape. Delivery no longer publishes it.
			result.ExchangeFolder = "exchange"
			event := events.Event{Seq: 1, TS: timestamp, SessionID: "s1", RunID: "r1", Type: events.FilesDelivered, Data: result}
			add(example.name, map[string]any{"v": 1, "kind": "event", "data": event})
			continue
		}
		delivered := false
		for len(stream) > 0 {
			event := <-stream
			if event.Type != events.FilesDelivered {
				continue
			}
			data := event.Data.(delivery.Result)
			data.ExchangeFolder = "exchange"
			for i := range data.Items {
				if data.Items[i].DeliveredPath != "" {
					data.Items[i].DeliveredPath = "exchange/" + data.Items[i].ExchangePath
				}
			}
			event.TS, event.Seq, event.Data = timestamp, 1, data
			add(example.name, map[string]any{"v": 1, "kind": "event", "data": event})
			delivered = true
			break
		}
		if !delivered {
			t.Fatalf("%s: delivery manager emitted no event", example.name)
		}
	}

	server = measuredServer(t, 0, 0)
	id := "s1"
	if _, err := server.writers.OpenSession(id); err != nil {
		t.Fatal(err)
	}
	write := func(seq int64, kind string, data map[string]any) events.LogCursor {
		t.Helper()
		event := events.Event{Seq: seq, TS: timestamp, SessionID: id, Type: kind, Data: data}
		cursor, err := server.writers.WriteRecord(event)
		if err != nil {
			t.Fatal(err)
		}
		server.projector.Apply(event, cursor)
		return cursor
	}
	start := write(1, events.SessionCreated, map[string]any{"session": map[string]any{
		"id": id, "label": "Open fixture", "created_at": timestamp, "run": map[string]any{"status": "idle"},
		"tools": []any{}, "messages": []any{},
	}})
	write(2, events.SessionRenamed, map[string]any{"label": "Renamed fixture"})
	for _, example := range []struct {
		name, key string
		have      *projection.Cursor
	}{
		{"chat-open-snapshot", "snapshot", nil},
		{"chat-open-patches", "patches", &projection.Cursor{Generation: start.Generation, Offset: start.Offset}},
		{"chat-open-stale-generation", "snapshot", &projection.Cursor{Generation: "previous.events", Offset: start.Offset}},
	} {
		body := map[string]any{"session_id": id}
		if example.have != nil {
			body["have"] = example.have
		}
		encoded, _ := json.Marshal(body)
		response := dispatch(t, server, fmt.Sprintf(`{"v":1,"kind":"request","id":%q,"route":"chat.open","body":%s}`, example.name, encoded))
		if response.Status != http.StatusOK || !json.Valid(response.Body) || !strings.Contains(string(response.Body), `"`+example.key+`":`) {
			t.Fatalf("%s = %d %s", example.name, response.Status, response.Body)
		}
		response.Body = bytes.ReplaceAll(response.Body, []byte(start.Generation), []byte("fixture.events"))
		add(example.name, response)
	}
	if output := os.Getenv("AGENTB_WRITE_PHONE_VECTORS"); output != "" {
		body, err := json.MarshalIndent(generated, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(output, body, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	existing := map[string]string{}
	for _, vector := range loadAppVectors(t).Vectors {
		existing[vector.Name] = vector.Bytes
	}
	for _, vector := range generated {
		if existing[vector.Name] != vector.Bytes {
			t.Errorf("%s differs from the product bytes", vector.Name)
		}
	}
}

// recordingDevice is the broker client's downstream half, observed.
type recordingDevice struct {
	mu    sync.Mutex
	units []map[string]any
	at    []time.Time
}

func (d *recordingDevice) Deliver(plaintext []byte) error {
	var unit map[string]any
	// arrival is stamped before the lock: a test reading the units under it must not count as latency
	arrived := time.Now()
	if err := json.Unmarshal(plaintext, &unit); err != nil {
		return err
	}
	d.mu.Lock()
	d.units, d.at = append(d.units, unit), append(d.at, arrived)
	d.mu.Unlock()
	return nil
}

func (d *recordingDevice) waitFor(t *testing.T, what string, match func(map[string]any) bool) map[string]any {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		d.mu.Lock()
		for _, unit := range d.units {
			if match(unit) {
				d.mu.Unlock()
				return unit
			}
		}
		d.mu.Unlock()
	}
	d.mu.Lock()
	kinds := []string{}
	for _, unit := range d.units {
		data, _ := unit["data"].(map[string]any)
		kinds = append(kinds, fmt.Sprintf("%v/%v/%v", unit["kind"], unit["session_id"], data["session_id"]))
	}
	d.mu.Unlock()
	t.Fatalf("the device never received %s; it received %v", what, kinds)
	return nil
}

// Item 2o7 (b)-(e) through the real server: a device connected to the stream gets a
// snapshot of every chat on connect; chat.create through the dispatcher makes a chat
// named as the desktop names one and the device sees it arrive as patches; a global
// event arrives as an event unit.
func TestAPairedDeviceSeesTheChatsAndIsAnswered2o7(t *testing.T) {
	server, registry, writers, _, _, root := consoleServer(t)
	defer writers.Close()
	// As main.go wires it: durable records feed the projection the stream reads.
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	existing, err := registry.Create("existing chat", server.ConfigSnapshot().DefaultAgentID(), root)
	if err != nil {
		t.Fatal(err)
	}
	device := &recordingDevice{}
	ctx, stop := context.WithCancel(context.Background())
	streamed := make(chan struct{})
	defer func() { stop(); <-streamed }()
	go func() { server.streamToDevice(ctx, device); close(streamed) }()
	device.waitFor(t, "a snapshot of the existing chat", func(unit map[string]any) bool {
		return unit["kind"] == "snapshot" && unit["session_id"] == existing.ID && unit["v"] == float64(1)
	})

	answer := server.DispatchAppMessage("broker:test", []byte(`{"v":1,"kind":"request","id":"00112233445566778899aabbccddeeff","route":"chat.create","body":{}}`))
	var response struct {
		Kind   string `json:"kind"`
		ID     string `json:"id"`
		Status int    `json:"status"`
		Body   struct {
			Session struct {
				ID    string `json:"id"`
				Label string `json:"label"`
			} `json:"session"`
		} `json:"body"`
	}
	if err := json.Unmarshal(answer, &response); err != nil || response.Kind != "response" || response.ID != "00112233445566778899aabbccddeeff" || response.Status != http.StatusCreated || response.Body.Session.ID == "" {
		t.Fatalf("chat.create answered %s (%v)", answer, err)
	}
	device.waitFor(t, "a patch for the new chat", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		return unit["kind"] == "patch" && data["session_id"] == response.Body.Session.ID
	})
	for _, route := range []string{"config", "update", "plan.go", "../api/config"} {
		refused := server.DispatchAppMessage("broker:test", []byte(`{"v":1,"kind":"request","id":"ffeeddccbbaa99887766554433221100","route":"`+route+`","body":{}}`))
		if !strings.Contains(string(refused), `"status":501`) {
			t.Fatalf("route %q was not refused 501: %s", route, refused)
		}
	}

	server.bus.Publish(events.New(events.ApprovalRequired, existing.ID, "r1", map[string]any{"call_id": "c1"}))
	server.bus.Publish(events.New(events.RunStopped, existing.ID, "r1", map[string]any{"reason": "done"}))
	server.bus.Publish(events.New("item.stuck", existing.ID, "r1", map[string]any{"item": "2ok"}))
	// A listed global event (2wt: only deviceSessionlessEvents reach a device).
	server.bus.Publish(events.New(events.ChatDeleted, "", "", map[string]any{"session_id": "gone"}))
	device.waitFor(t, "the global event", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		return unit["kind"] == "event" && data["type"] == events.ChatDeleted
	})
}

// Item 2o7 (a): a pairing starts the session and revoke ends it; with no pairing
// nothing is started.
func TestThePairedSessionStartsWithThePairingAndEndsWithRevoke2o7(t *testing.T) {
	server, _, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	dialed := make(chan struct{}, 8)
	client := &BrokerClient{status: broker.Status{State: "not paired"}, dial: func(context.Context) (broker.Transport, error) {
		dialed <- struct{}{}
		return nil, errors.New("scripted: no network in this test")
	}}
	server.SetBrokerHost(client)
	select {
	case <-dialed:
		t.Fatal("a connection was attempted with no pairing")
	case <-time.After(100 * time.Millisecond):
	}
	client.startSession(broker.Pairing{DeviceKeyID: []byte{1, 2, 3}})
	select {
	case <-dialed:
	case <-time.After(5 * time.Second):
		t.Fatal("the paired session never dialed")
	}
	client.mu.Lock()
	running := client.client != nil
	client.stopSessionLocked()
	stopped := client.client == nil
	client.mu.Unlock()
	if !running || !stopped {
		t.Fatalf("running=%v stopped=%v", running, stopped)
	}
	for len(dialed) > 0 {
		<-dialed
	}
	select {
	case <-dialed:
		t.Fatal("the session dialed again after it was stopped")
	case <-time.After(1500 * time.Millisecond):
	}
}

func TestPairingAgainStopsTheOldSessionBeforeTheNewDial2t1(t *testing.T) {
	server, _, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	var mu sync.Mutex
	var first context.Context
	secondSawStopped := make(chan bool, 1)
	firstCanceled := make(chan struct{})
	releaseFirst := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseFirst) })
	defer release()
	dials := 0
	client := &BrokerClient{status: broker.Status{State: "not paired"}, dial: func(ctx context.Context) (broker.Transport, error) {
		mu.Lock()
		dials++
		call := dials
		if call == 1 {
			first = ctx
		}
		if call == 2 {
			secondSawStopped <- first != nil && first.Err() != nil
		}
		mu.Unlock()
		<-ctx.Done()
		if call == 1 {
			close(firstCanceled)
			<-releaseFirst
		}
		return nil, ctx.Err()
	}}
	server.SetBrokerHost(client)
	client.startSession(broker.Pairing{DeviceKeyID: []byte{1}})
	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		started := first != nil
		mu.Unlock()
		if started || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	client.startSession(broker.Pairing{DeviceKeyID: []byte{2}})
	select {
	case <-firstCanceled:
	case <-time.After(time.Second):
		t.Fatal("the first session was not canceled")
	}
	select {
	case <-secondSawStopped:
		t.Fatal("the next session dialed before the previous dial returned")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case stopped := <-secondSawStopped:
		if !stopped {
			t.Fatal("the replacement dial began before the old session stopped")
		}
	case <-time.After(time.Second):
		t.Fatal("the replacement session did not dial")
	}
	client.mu.Lock()
	client.stopSessionLocked()
	client.mu.Unlock()
}

// Item 2ws: each agents row a device reads carries that agent's tools, the
// read-only row says so, and a `tool` naming an agent reaches the device.
func TestADeviceSeesEachAgentsToolsAndAToggleReachesIt2ws(t *testing.T) {
	server := dispatchServer(t)
	server.mu.Lock()
	server.cfg.Agents = append(server.cfg.Agents, config.Agent{Name: "Second", B: "remote", Toolset: []string{"read_file", "shell"}, Effort: "high"})
	server.mu.Unlock()
	second := config.AgentID("Second")
	type row struct {
		ID       string `json:"id"`
		ReadOnly bool   `json:"read_only"`
		Tools    []struct {
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		} `json:"tools"`
	}
	stateRead := 0
	rows := func() map[string]row {
		stateRead++
		response := dispatch(t, server, fmt.Sprintf(`{"v":1,"kind":"request","id":"state-%d","route":"state","body":{}}`, stateRead))
		if strings.Contains(string(response.Body), `"effort"`) {
			t.Fatalf("phone profile answer grew the desktop-only effort field: %s", response.Body)
		}
		var body struct {
			Agents []row `json:"agents"`
		}
		if err := json.Unmarshal(response.Body, &body); err != nil || response.Status != 200 {
			t.Fatalf("state = %d %s (%v)", response.Status, response.Body, err)
		}
		byID := map[string]row{}
		for _, agent := range body.Agents {
			byID[agent.ID] = agent
		}
		return byID
	}
	enabled := func(agent row, name string) (bool, bool) {
		for _, tool := range agent.Tools {
			if tool.Name == name {
				return tool.Enabled, true
			}
		}
		return false, false
	}
	agents := rows()
	if len(agents["agent_b"].Tools) == 0 || !agents["agent_b"].ReadOnly {
		t.Fatalf("agent_b row = %+v", agents["agent_b"])
	}
	if on, ok := enabled(agents[second], "shell"); !ok || !on || agents[second].ReadOnly {
		t.Fatalf("second row = %+v", agents[second])
	}
	if on, ok := enabled(agents[second], "write_file"); !ok || on {
		t.Fatalf("second row lists write_file %v %v: %+v", on, ok, agents[second])
	}
	device := &recordingDevice{}
	ctx, stop := context.WithCancel(context.Background())
	streamed := make(chan struct{})
	defer func() { stop(); <-streamed }()
	go func() { server.streamToDevice(ctx, device); close(streamed) }()
	time.Sleep(50 * time.Millisecond)
	toggled := dispatch(t, server, `{"v":1,"kind":"request","id":"ab","route":"tool","body":{"name":"shell","agent_id":"`+second+`","enabled":false}}`)
	if toggled.Status != 200 {
		t.Fatalf("tool = %d %s", toggled.Status, toggled.Body)
	}
	if on, _ := enabled(rows()[second], "shell"); on {
		t.Fatal("the state row still has shell enabled after the toggle")
	}
	device.waitFor(t, "the agent's tools after the toggle", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		payload, _ := data["data"].(map[string]any)
		agent, _ := payload["agent"].(map[string]any)
		if unit["kind"] != "event" || data["type"] != events.AgentTools || agent["id"] != second {
			return false
		}
		tools, _ := agent["tools"].([]any)
		for _, tool := range tools {
			if entry, _ := tool.(map[string]any); entry["name"] == "shell" {
				return entry["enabled"] == false
			}
		}
		return false
	})
	refused := dispatch(t, server, `{"v":1,"kind":"request","id":"ac","route":"tool","body":{"name":"shell","agent_id":"agent_b","enabled":false}}`)
	if refused.Status != 400 || !strings.Contains(string(refused.Body), `"error":"agent_b tools are read-only"`) || !strings.Contains(string(refused.Body), `"field":"agent_id"`) {
		t.Fatalf("read-only refusal = %d %s", refused.Status, refused.Body)
	}
}

// Item 2wt (a): a device receives a session-less event only when its type is
// on deviceSessionlessEvents; anything else is dropped and counted.
func TestADeviceReceivesOnlyTheListedSessionlessEvents2wt(t *testing.T) {
	server := dispatchServer(t)
	device := &recordingDevice{}
	ctx, stop := context.WithCancel(context.Background())
	streamed := make(chan struct{})
	defer func() { stop(); <-streamed }()
	go func() { server.streamToDevice(ctx, device); close(streamed) }()
	time.Sleep(50 * time.Millisecond)
	server.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": map[string]any{"workspace": "C:/stand-in"}}))
	server.bus.Publish(events.New(events.UpdateChanged, "", "", map[string]any{"state": "idle"}))
	server.bus.Publish(events.New(events.ConnectionHealth, "", "", map[string]any{"id": "local"}))
	server.bus.Publish(events.New(events.ChatDeleted, "", "", map[string]any{"session_id": "gone"}))
	server.bus.Publish(events.New(events.ChatListPatch, "", "", map[string]any{"operation": "add", "path": "folder"}))
	device.waitFor(t, "the chat list patch", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		return data["type"] == events.ChatListPatch
	})
	device.mu.Lock()
	got := map[string]int{}
	for _, unit := range device.units {
		if data, _ := unit["data"].(map[string]any); unit["kind"] == "event" {
			got[fmt.Sprint(data["type"])]++
		}
	}
	device.mu.Unlock()
	if got[events.ChatDeleted] != 1 || got[events.ConfigChanged]+got[events.UpdateChanged]+got[events.ConnectionHealth] != 0 {
		t.Fatalf("the device received %v", got)
	}
	dropped := server.phone.Stream.Dropped()
	if dropped[events.ConfigChanged] != 1 || dropped[events.UpdateChanged] != 1 || dropped[events.ConnectionHealth] != 1 || len(dropped) != 3 {
		t.Fatalf("dropped = %v", dropped)
	}
	document, err := os.ReadFile(filepath.Join("..", "..", "docs", "app-message-v1.md"))
	if err != nil {
		t.Fatal(err)
	}
	listed := "A device receives these session-less events and no others: `" + strings.Join(deviceSessionlessEvents, "`, `") + "`."
	if !strings.Contains(string(document), listed) {
		t.Fatalf("docs/app-message-v1.md does not say %q", listed)
	}
}

// Item 2wt (b): every row the PROFILES page lists from state.tools toggles.
func TestEveryListedToolTogglesOnAnAgent2wt(t *testing.T) {
	server := dispatchServer(t)
	server.mu.Lock()
	server.cfg.Agents = append(server.cfg.Agents, config.Agent{Name: "Second", B: "remote", Toolset: config.FullToolset()})
	server.mu.Unlock()
	second := config.AgentID("Second")
	listed := server.snapshotWithSessions(map[string]any{}, false)["tools"].([]map[string]string)
	refused := []string{}
	for _, tool := range listed {
		answer := dispatch(t, server, `{"v":1,"kind":"request","id":"ad","route":"tool","body":{"name":"`+tool["name"]+`","agent_id":"`+second+`","enabled":false}}`)
		if answer.Status != 200 {
			refused = append(refused, fmt.Sprintf("%s=%d", tool["name"], answer.Status))
		}
	}
	if len(refused) > 0 || len(listed) != len(config.FullToolset()) {
		t.Fatalf("listed %d of %d tools; refused %v", len(listed), len(config.FullToolset()), refused)
	}
}

// Item 2wu: a stand-in reply streamed to a paired device; mid runs after each
// token. Returns the device's patch units in arrival order, when the last text
// arrived, and when the PC had the last token: when its patch reached a projection
// subscriber, as the PC's own page gets it.
func streamStandInReplyToDevice(t *testing.T, tokens int, every time.Duration, mid func(index int, chat string, bus *events.Bus)) ([]map[string]any, time.Time, time.Time) {
	t.Helper()
	server, registry, writers, _, _, root := consoleServer(t)
	t.Cleanup(func() { writers.Close() })
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	server.bus.SetTransientSink(server.projector.ApplyTransient)
	chat, err := registry.Create("streamed", server.ConfigSnapshot().DefaultAgentID(), root)
	if err != nil {
		t.Fatal(err)
	}
	device := &recordingDevice{}
	ctx, stop := context.WithCancel(context.Background())
	streamed := make(chan struct{})
	t.Cleanup(func() { stop(); <-streamed })
	go func() { server.streamToDevice(ctx, device); close(streamed) }()
	device.waitFor(t, "the chat's snapshot", func(unit map[string]any) bool { return unit["kind"] == "snapshot" && unit["session_id"] == chat.ID })
	_, pcPatches, unsubscribe, err := server.projector.SubscribeSnapshot(server.writers.SessionCursors())
	if err != nil {
		t.Fatal(err)
	}
	var pcMu sync.Mutex
	var ended time.Time
	pcDone := make(chan struct{})
	go func() {
		defer close(pcDone)
		for patch := range pcPatches {
			for _, operation := range patch.Operations {
				if operation.Op == "append" && strings.HasSuffix(operation.Path, "/text") {
					pcMu.Lock()
					ended = time.Now()
					pcMu.Unlock()
				}
			}
		}
	}()
	server.bus.Publish(events.New(events.RunStarted, chat.ID, "r1", map[string]any{}))
	server.bus.Publish(events.New(events.ModelRequest, chat.ID, "r1", map[string]any{"turn": 1}))
	var pc strings.Builder
	for index := 0; index < tokens; index++ {
		token := fmt.Sprintf("t%d ", index)
		pc.WriteString(token)
		server.bus.Publish(events.New(events.ModelDelta, chat.ID, "r1", map[string]any{"turn": 1, "kind": "content", "text": token}))
		if mid != nil {
			mid(index, chat.ID, server.bus)
		}
		time.Sleep(every)
	}
	// the text is assembled once per poll, not once per unit: the per-unit form held the device's lock
	// for 54-170 ms a poll and the last frame waited up to 109 ms behind it (item 3bp W0)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		device.mu.Lock()
		whole := deviceText(device.units) == pc.String()
		device.mu.Unlock()
		if whole {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the device never received the whole text")
		}
	}
	unsubscribe()
	<-pcDone
	server.bus.Publish(events.New(events.ModelResponse, chat.ID, "r1", map[string]any{"turn": 1, "content": pc.String()}))
	device.waitFor(t, "the response", func(unit map[string]any) bool {
		encoded, _ := json.Marshal(unit)
		return unit["kind"] == "patch" && strings.Contains(string(encoded), `"done":true`)
	})
	device.mu.Lock()
	defer device.mu.Unlock()
	units := []map[string]any{}
	var last time.Time
	for index, unit := range device.units {
		if data, _ := unit["data"].(map[string]any); unit["kind"] == "patch" && data["session_id"] == chat.ID {
			units = append(units, unit)
			if deviceText([]map[string]any{unit}) != "" {
				last = device.at[index]
			}
		}
	}
	return units, last, ended
}

// deviceText is the reply text a device rebuilds from the units' appends.
func deviceText(units []map[string]any) string {
	var text strings.Builder
	for _, unit := range units {
		data, _ := unit["data"].(map[string]any)
		operations, _ := data["operations"].([]any)
		for _, operation := range operations {
			if op, _ := operation.(map[string]any); op["op"] == "append" && strings.HasSuffix(fmt.Sprint(op["path"]), "/text") {
				text.WriteString(fmt.Sprint(op["value"]))
			}
		}
	}
	return text.String()
}

func deviceUnitBytes(units []map[string]any) int {
	total := 0
	for _, unit := range units {
		encoded, _ := json.Marshal(unit)
		total += len(encoded)
	}
	return total
}

// raceTickAllowance is the last token's bound under -race (item 2wz): the detector
// slows the scheduler several-fold, and hosted CI measured 162-206 ms where an
// unraced run measures 18-40 ms; the 2wu guarantee is measured without it.
const raceTickAllowance = 4 * deviceStreamTick

func TestAStreamedReplyReachesADeviceInTicks2wu(t *testing.T) {
	const tokens, every = 1000, 20 * time.Millisecond
	started := time.Now()
	units, last, ended := streamStandInReplyToDevice(t, tokens, every, nil)
	duration := time.Since(started)
	text, deltas := 0, 0
	for _, unit := range units {
		if deviceText([]map[string]any{unit}) != "" {
			text++
		}
		encoded, _ := json.Marshal(unit)
		deltas += strings.Count(string(encoded), `"type":"model.delta"`)
	}
	// 2wv (e): a token's own timeline entry stays on the PC.
	if deltas > 0 {
		t.Fatalf("%d model.delta timeline entries reached the device", deltas)
	}
	// 2x3: /activity goes to the device when it changes, not on every frame.
	activities, changes, previous := 0, 0, ""
	for _, unit := range units {
		data, _ := unit["data"].(map[string]any)
		operations, _ := data["operations"].([]any)
		for _, operation := range operations {
			if op, _ := operation.(map[string]any); op["op"] == "replace" && op["path"] == "/activity" {
				encoded, _ := json.Marshal(op["value"])
				activities++
				if string(encoded) != previous {
					changes++
				}
				previous = string(encoded)
			}
		}
	}
	bytes := deviceUnitBytes(units)
	t.Logf("%d tokens over %s: %d patch frames (%d with text, %d with /activity, %d changes), %d bytes; last text %s after the last token", tokens, duration.Round(time.Millisecond), len(units), text, activities, changes, bytes, last.Sub(ended).Round(time.Millisecond))
	if activities != changes {
		t.Fatalf("%d /activity values reached the device for %d changes", activities, changes)
	}
	// 191,680 before; about 100,100 after. What remains is each frame's two cursors
	// and envelope and the text twice (/run/partial and the chat entry).
	if bytes >= 110_000 {
		t.Fatalf("%d bytes reached the device for %d tokens; under 110000", bytes, tokens)
	}
	if limit := int(duration/deviceStreamTick) + 2; text > limit {
		t.Fatalf("%d text frames for %d tokens; at most %d", text, tokens, limit)
	}
	// One tick, and the scheduler's few milliseconds on a loaded test machine.
	limit := deviceStreamTick + 30*time.Millisecond
	if raceDetector {
		limit = raceTickAllowance
	}
	if late := last.Sub(ended); late > limit {
		t.Fatalf("the last token reached the device %s after the PC had it; at most %s", late, limit)
	}
}

func TestARunStateChangeKeepsItsPlaceAmongMergedText2wu(t *testing.T) {
	units, _, _ := streamStandInReplyToDevice(t, 40, 2*time.Millisecond, func(index int, chat string, bus *events.Bus) {
		if index == 19 {
			bus.Publish(events.New(events.ApprovalRequired, chat, "r1", map[string]any{"call_id": "c1"}))
		}
	})
	paused := slices.IndexFunc(units, func(unit map[string]any) bool {
		encoded, _ := json.Marshal(unit)
		return strings.Contains(string(encoded), `"status":"paused"`)
	})
	if paused < 0 {
		t.Fatal("the device never saw the run pause")
	}
	before, after := deviceText(units[:paused]), deviceText(units[paused+1:])
	var want strings.Builder
	for index := 0; index < 20; index++ {
		fmt.Fprintf(&want, "t%d ", index)
	}
	if before != want.String() || !strings.HasPrefix(after, "t20 ") {
		t.Fatalf("before the pause %q; after it %q", before, after)
	}
}

// The operator's own stream is not merged: one patch frame per token still.
func TestThePCStreamStillSendsOnePatchPerToken2wu(t *testing.T) {
	server, registry, writers, _, _, root := consoleServer(t)
	defer writers.Close()
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	chat, err := registry.Create("streamed", server.ConfigSnapshot().DefaultAgentID(), root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	page := &controlledSSEWriter{header: make(http.Header), entered: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		server.sse(page, httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx))
		close(done)
	}()
	<-page.entered
	server.bus.Publish(events.New(events.ModelRequest, chat.ID, "r1", map[string]any{"turn": 1}))
	const tokens = 200
	for index := 0; index < tokens; index++ {
		server.bus.Publish(events.New(events.ModelDelta, chat.ID, "r1", map[string]any{"turn": 1, "kind": "content", "text": "x"}))
	}
	count := 0
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if count = strings.Count(string(page.Bytes()), `"path":"/chat/turn:r1:1/text"`); count >= tokens {
			break
		}
	}
	cancel()
	<-done
	if count != tokens {
		t.Fatalf("the PC's stream carried %d text appends for %d tokens", count, tokens)
	}
}

// Item 2wv (c): every row a chat's Settings "Current session" list shows toggles
// through the route the switch posts to, and the list is the whole toolset.
func TestEveryCurrentSessionToolToggles2wv(t *testing.T) {
	server, registry, writers, _, _, root := consoleServer(t)
	defer writers.Close()
	chat, err := registry.Create("tools", server.ConfigSnapshot().DefaultAgentID(), root)
	if err != nil {
		t.Fatal(err)
	}
	listed, refused := []string{}, []string{}
	for _, tool := range chat.Snapshot().Tools {
		listed = append(listed, tool.Name)
		request := httptest.NewRequest(http.MethodPost, "/api/tools/"+tool.Name, strings.NewReader(`{"session_id":"`+chat.ID+`","enabled":`+fmt.Sprint(!tool.Enabled)+`}`))
		answer := httptest.NewRecorder()
		server.toggleTool(answer, request)
		if answer.Code != http.StatusOK {
			refused = append(refused, fmt.Sprintf("%s=%d", tool.Name, answer.Code))
		}
	}
	if len(refused) > 0 || !slices.Equal(listed, config.FullToolset()) {
		t.Fatalf("listed %v; refused %v", listed, refused)
	}
}

// Item 2wx (a): a paired device's state answer carries the listed keys and no
// others; the document states the same list.
func TestADevicesStateCarriesOnlyTheListedKeys2wx(t *testing.T) {
	server := dispatchServer(t)
	answer := dispatch(t, server, `{"v":1,"kind":"request","id":"ab","route":"state","body":{}}`)
	var body map[string]json.RawMessage
	if err := json.Unmarshal(answer.Body, &body); err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(maps.Keys(body))
	if !slices.Equal(keys, slices.Sorted(slices.Values(deviceStateKeys))) {
		t.Fatalf("a device's state carries %v", keys)
	}
	document, err := os.ReadFile(filepath.Join("..", "..", "docs", "app-message-v1.md"))
	if err != nil {
		t.Fatal(err)
	}
	listed := "A device's `state` carries these keys and no others: `" + strings.Join(deviceStateKeys, "`, `") + "`."
	if !strings.Contains(string(document), listed) {
		t.Fatalf("docs/app-message-v1.md does not say %q", listed)
	}
}

// 2wy's end to end: 260 chats, because the fixture costs ~19 ms a chat on
// Windows; the 3,000-chat walk is TestTheDeviceListWalksThreeThousandChats2wy,
// and the 3,000-chat bytes were measured once with chats raised (NOTES.md).
func TestADevicesChatListArrivesRecentFirstAndPages2wy(t *testing.T) {
	chats := 260
	server := measuredServer(t, chats, 1)
	for chat := 0; chat < 5; chat++ {
		id := fmt.Sprintf("chat-%d", chat)
		if chat < 3 {
			server.bus.Publish(events.New(events.RunStarted, id, "busy", map[string]any{"run_id": "busy"}))
		} else {
			server.bus.Publish(events.New(events.ApprovalRequired, id, "busy", map[string]any{"call_id": "c", "name": "shell"}))
		}
	}
	live, device := newPhoneStreamState(), &recordingDevice{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { server.streamUnitsToDeviceOpening(ctx, device, nil, live); close(done) }()
	defer func() { cancel(); <-done }()
	listed := device.waitFor(t, "the list snapshot", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		return data["type"] == events.ChatListSnapshot
	})
	payload := listed["data"].(map[string]any)["data"].(map[string]any)
	joined := map[string]bool{}
	for count := -1; ; time.Sleep(300 * time.Millisecond) {
		device.mu.Lock()
		settled := len(device.units) == count
		count = len(device.units)
		device.mu.Unlock()
		if settled {
			break
		}
	}
	device.mu.Lock()
	joinBytes := 0
	for _, unit := range device.units {
		encoded, _ := appCanonical(unit)
		joinBytes += len(encoded)
		if unit["kind"] == "snapshot" {
			joined[unit["session_id"].(string)] = true
		}
	}
	device.mu.Unlock()
	t.Logf("2wy join of %d chats: %d rows, %d bytes", chats, len(joined), joinBytes)
	if payload["total"] != float64(chats) {
		t.Fatalf("the list snapshot = %v", payload)
	}
	for chat := 0; chat < 5; chat++ {
		if !joined[fmt.Sprintf("chat-%d", chat)] {
			t.Fatalf("running or waiting chat-%d was not joined", chat)
		}
	}
	if len(joined) != 5+deviceListPage {
		t.Fatalf("the join sent %d rows", len(joined))
	}

	var state struct {
		Sessions map[string]projection.Snapshot `json:"sessions"`
		Total    int                            `json:"total"`
		Next     string                         `json:"next"`
	}
	answer := dispatch(t, server, `{"v":1,"kind":"request","id":"s","route":"state","body":{}}`)
	if err := json.Unmarshal(answer.Body, &state); err != nil || len(state.Sessions) != 5+deviceListPage || state.Total != chats || state.Next != payload["next"] {
		t.Fatalf("a device's state = %d rows, total %d, next %q (%v)", len(state.Sessions), state.Total, state.Next, err)
	}
	t.Logf("2wy device state of %d chats: %d rows, %d bytes", chats, len(state.Sessions), len(answer.Body))

	seen := maps.Clone(joined)
	// A chat outside the loaded page that starts running reaches the device as a row.
	outside := ""
	for chat := chats - 1; outside == ""; chat-- {
		if id := fmt.Sprintf("chat-%d", chat); !joined[id] {
			outside = id
		}
	}
	// 2wz: its row carries the folder and activity a join row carries.
	chatStore := chatstore.New(t.TempDir())
	server.chats.SetStore(chatStore)
	if _, err := chatStore.AddFolder("", "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := chatStore.Create(outside, outside, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := chatStore.Move(outside, "work"); err != nil {
		t.Fatal(err)
	}
	if err := chatStore.NoteActivity(outside, time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC), nil, nil); err != nil {
		t.Fatal(err)
	}
	server.bus.Publish(events.New(events.ChatListPatch, "", "", map[string]any{"operation": "move", "session_id": outside, "folder": "work"}))
	device.waitFor(t, "the move", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		payload, _ := data["data"].(map[string]any)
		return payload["operation"] == "move" && payload["session_id"] == outside
	})
	server.bus.Publish(events.New(events.RunStarted, outside, "late", map[string]any{"run_id": "late"}))
	var row map[string]any
	device.waitFor(t, "the outside chat's row", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		payload, _ := data["data"].(map[string]any)
		row, _ = payload["session"].(map[string]any)
		return data["type"] == events.ChatListPatch && payload["operation"] == "upsert" && row["id"] == outside
	})
	rows := server.projector.CurrentSnapshot()
	server.decorateChatList(rows)
	if want := rows[outside]; want.Folder != "work" || want.LastActivity == "" || row["folder"] != want.Folder || row["last_activity"] != want.LastActivity {
		t.Fatalf("the upsert row carried folder %v, last_activity %v; a join row carries %q, %q", row["folder"], row["last_activity"], want.Folder, want.LastActivity)
	}
	seen[outside] = true
	server.bus.Publish(events.New(events.SessionRenamed, outside, "", map[string]any{"label": "renamed outside"}))
	device.waitFor(t, "the outside chat's title", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		return unit["kind"] == "patch" && data["session_id"] == outside && strings.Contains(fmt.Sprint(data["operations"]), "renamed outside")
	})

	before, pages := state.Next, 0
	for before != "" {
		body, _ := json.Marshal(map[string]any{"before": before, "n": deviceListPage})
		var page struct {
			Sessions map[string]projection.Snapshot `json:"sessions"`
			Next     *string                        `json:"next"`
		}
		raw := server.dispatchAppMessage("device-1", []byte(`{"v":1,"kind":"request","id":"p","route":"chat.list.page","body":`+string(body)+`}`), live)
		var response appResponseUnit
		if json.Unmarshal(raw, &response) != nil || response.Status != http.StatusOK || json.Unmarshal(response.Body, &page) != nil {
			t.Fatalf("chat.list.page = %s", raw)
		}
		if pages++; page.Next != nil && len(page.Sessions) != deviceListPage || len(page.Sessions) > deviceListPage {
			t.Fatalf("page %d carried %d rows", pages, len(page.Sessions))
		}
		for id, row := range page.Sessions {
			if seen[id] {
				t.Fatalf("page %d repeated %s", pages, id)
			}
			if row.Chat != nil {
				t.Fatalf("page %d carried %s's transcript", pages, id)
			}
			seen[id] = true
		}
		if before = ""; page.Next != nil {
			before = *page.Next
		}
	}
	if len(seen) != chats {
		t.Fatalf("the pages walked %d of %d chats", len(seen), chats)
	}
}

func TestTheDeviceListWalksThreeThousandChats2wy(t *testing.T) {
	sessions := map[string]projection.Snapshot{}
	base := time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)
	for chat := 0; chat < 3000; chat++ {
		value := projection.Snapshot{ID: fmt.Sprintf("chat-%d", chat), LastActivity: base.Add(time.Duration(chat%1500) * time.Second).Format(time.RFC3339Nano)}
		switch chat {
		case 0, 1, 2:
			value.Run.Status = "running"
		case 3, 4:
			value.PendingApproval = &projection.ChatEntry{Type: "notice"}
		}
		sessions[value.ID] = value
	}
	page, next, ok := deviceChatPage(sessions, "", "", deviceListPage)
	if !ok || len(page) != 205 || next == "" {
		t.Fatalf("the first page = %d rows, next %q", len(page), next)
	}
	seen := maps.Clone(page)
	last := next
	for pages := 1; next != ""; pages++ {
		page, next, ok = deviceChatPage(sessions, "", next, deviceListPage)
		if !ok || pages <= 3 && len(page) != deviceListPage {
			t.Fatalf("page %d = %d rows", pages, len(page))
		}
		for id, value := range page {
			if _, repeated := seen[id]; repeated || value.LastActivity+"|"+id >= last && value.LastActivity != base.Add(1499*time.Second).Format(time.RFC3339Nano) {
				t.Fatalf("page %d repeated or reordered %s", pages, id)
			}
			seen[id] = value
		}
		if next != "" {
			last = next
		}
	}
	if len(seen) != 3000 {
		t.Fatalf("the pages walked %d of 3000 chats", len(seen))
	}
	if _, _, ok := deviceChatPage(sessions, "", "not a cursor", deviceListPage); ok {
		t.Fatal("a cursor this desktop did not give was taken")
	}
}

func TestDurablePhoneSubmit2yo(t *testing.T) {
	for _, mode := range []string{"row", "evicted", "restart", "different"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int64
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); writeModelDone(w) }))
			defer model.Close()
			f := newAgentConnectionFixture(t, model.URL, model.URL)
			wait := func(want int64) {
				t.Helper()
				deadline := time.Now().Add(10 * time.Second)
				for calls.Load() < want || f.scheduler.Active(f.session.ID) {
					if time.Now().After(deadline) {
						t.Fatal("stand-in did not finish")
					}
					time.Sleep(time.Millisecond)
				}
			}
			const id = "0123456789abcdef0123456789abcdef"
			unit := []byte(fmt.Sprintf(`{"v":1,"kind":"request","id":%q,"route":"message","body":{"session_id":%q,"text":"fixture"}}`, id, f.session.ID))
			if mode == "row" {
				if _, err := f.scheduler.Submit(context.Background(), f.session.ID, "fixture"); err != nil {
					t.Fatal(err)
				}
				wait(1)
			}
			send := func(raw []byte) {
				t.Helper()
				if response := f.server.DispatchAppMessage("pairing", raw); !bytes.Contains(response, []byte(`"status":202`)) {
					t.Fatalf("refused: %s", response)
				}
			}
			send(unit)
			want := int64(1)
			if mode == "row" {
				want = 2
			}
			wait(want)
			rows := func() []map[string]any {
				t.Helper()
				p, err := projection.ProjectFileState(filepath.Join(f.server.roots.Data, "chats", f.session.ID+".jsonl"), 0)
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(p.Chat)
				var all []map[string]any
				json.Unmarshal(raw, &all)
				var users []map[string]any
				for _, r := range all {
					if r["type"] == "user" {
						users = append(users, r)
					}
				}
				return users
			}
			first := rows()
			key := first[len(first)-1]["key"]
			switch mode {
			case "row":
				f.server.SetProjection(projection.NewStore(), f.writers)
				if _, err := f.server.projector.Snapshot(f.writers.SessionCursors()); err != nil {
					t.Fatal(err)
				}
				for _, route := range []string{"chat.open", "chat.history", "resync"} {
					request := []byte(fmt.Sprintf(`{"v":1,"kind":"request","id":%q,"route":%q,"body":{"session_id":%q}}`, "read-"+route, route, f.session.ID))
					response := f.server.DispatchAppMessage("pairing", request)
					if !bytes.Contains(response, []byte(`"request_id":"`+id+`"`)) {
						t.Fatalf("%s dropped request identity: %s", route, response)
					}
				}
				if first[0]["request_id"] != nil || first[1]["request_id"] != id {
					t.Fatal("request identity missing or on PC row", first)
				}
			case "evicted":
				f.server.appRequests = appRequestCache{}
				send(unit)
				wait(1)
				if calls.Load() != 1 || len(rows()) != 1 || rows()[0]["key"] != key {
					t.Fatal("evicted submit ran twice")
				}
			case "restart":
				f = newAgentConnectionFixture(t, model.URL, model.URL, f)
				send(unit)
				wait(1)
				if calls.Load() != 1 || len(rows()) != 1 || rows()[0]["key"] != key {
					t.Fatal("restarted submit ran twice")
				}
			case "different":
				send(bytes.Replace(unit, []byte(id), []byte("fedcba9876543210fedcba9876543210"), 1))
				wait(2)
				if calls.Load() != 2 || len(rows()) != 2 || rows()[1]["request_id"] != "fedcba9876543210fedcba9876543210" {
					t.Fatal("different identity lost")
				}
			}
		})
	}
}

func TestDistinctQueuedPhoneSubmits2yo(t *testing.T) {
	var calls atomic.Int64
	release := make(chan struct{})
	var once sync.Once
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			<-release
		}
		writeModelDone(w)
	}))
	defer func() { once.Do(func() { close(release) }); model.Close() }()
	f := newAgentConnectionFixture(t, model.URL, model.URL)
	for n := 0; n < 3; n++ {
		unit := []byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"%032x","route":"message","body":{"session_id":%q,"text":"fixture"}}`, n, f.session.ID))
		if response := f.server.DispatchAppMessage("pairing", unit); !bytes.Contains(response, []byte(`"status":202`)) {
			t.Fatalf("refused: %s", response)
		}
	}
	users := 0
	for _, m := range f.session.MessagesCopy() {
		if m.Role == "user" {
			users++
		}
	}
	if users != 3 {
		t.Fatal("different queued identities merged", users)
	}
	once.Do(func() { close(release) })
	deadline := time.Now().Add(10 * time.Second)
	for f.scheduler.Active(f.session.ID) {
		if time.Now().After(deadline) {
			t.Fatal("stand-in did not finish")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestPhoneRetry38w(t *testing.T) {
	var calls atomic.Int64
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); writeModelDone(w) }))
	defer model.Close()
	f := newAgentConnectionFixture(t, model.URL, model.URL)
	f.server.SetFileUndoStore(tools.NewFileUndoStore(t.TempDir()))
	f.server.SetProjection(projection.NewStore(), f.writers)
	f.server.bus.SetSink(nil)
	f.server.bus.SetDurableSink(f.writers.WriteRecord, f.server.projector.Apply, f.server.projector.MarkStale)
	send := func(id, route, body string) []byte {
		return f.server.DispatchAppMessage("pairing", []byte(fmt.Sprintf(`{"v":1,"kind":"request","id":%q,"route":%q,"body":{"session_id":%q,%s}}`, id, route, f.session.ID, body)))
	}
	wait := func(want int64) {
		deadline := time.Now().Add(10 * time.Second)
		for calls.Load() < want || f.scheduler.Active(f.session.ID) {
			if time.Now().After(deadline) {
				t.Fatal("run timed out")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	send("one", "message", `"text":"fixture"`)
	wait(1)
	run := f.session.Snapshot().Run.LastRunID
	body := fmt.Sprintf(`"run_id":%q,"preview":`, run)
	if _, err := f.server.projector.Snapshot(f.writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	if got := send("two", "chat.retry", body+"true"); !bytes.Contains(got, []byte(`"files":0`)) {
		t.Fatalf("preview %s", got)
	}
	got := send("three", "chat.retry", body+"false")
	if !bytes.Contains(got, []byte(`"status":202`)) {
		t.Fatalf("retry %s", got)
	}
	wait(2)
	if !bytes.Equal(got, send("three", "chat.retry", body+"false")) || calls.Load() != 2 {
		t.Fatal("repeat")
	}
	if got := send("four", "chat.retry", body+"false"); !bytes.Contains(got, []byte(`"status":409`)) {
		t.Fatal("stale run accepted")
	}
	state, err := projection.ProjectFileState(filepath.Join(f.server.roots.Data, "chats", f.session.ID+".jsonl"), 0)
	if err != nil {
		t.Fatal(err)
	}
	replies := 0
	for _, m := range state.Messages {
		if m.Role == "assistant" {
			replies++
		}
	}
	if replies != 1 {
		t.Fatalf("replay retained %d replies in model history", replies)
	}
}

func TestPhoneExport38y(t *testing.T) {
	f := newAgentConnectionFixture(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	f.server.SetProjection(projection.NewStore(), f.writers)
	f.server.bus.SetSink(nil)
	f.server.bus.SetDurableSink(f.writers.WriteRecord, f.server.projector.Apply, f.server.projector.MarkStale)
	id := f.session.ID
	args := map[string]any{"html": "<ab-chart title=\"Counts\">A: 1250</ab-chart>"}
	result := tools.NewVisualization(nil).CallDetailed(context.Background(), f.session, args)
	f.server.bus.Publish(events.New(events.ToolCallEvent, id, "run", map[string]any{"name": "visualization", "args": args, "call_id": "sample"}))
	f.server.bus.Publish(events.New(events.ToolResult, id, "run", map[string]any{"name": "visualization", "ok": true, "call_id": "sample", "visualization": result.Metadata["visualization"]}))
	if _, err := f.server.projector.Snapshot(f.writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	got := f.server.DispatchAppMessage("pairing", []byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"export","route":"chat.export","body":{"session_id":%q,"entry_key":"tool:sample"}}`, id)))
	if !bytes.Contains(got, []byte(`["A","1250"]`)) {
		t.Fatalf("export: %s", got)
	}
}
