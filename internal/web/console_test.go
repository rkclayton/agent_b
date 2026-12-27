package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/chats"
	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/skills"
	"harness/internal/stats"
	"harness/internal/tools"
)

func TestActivityClearRequiresConfirmationAndScopesTheProfile(t *testing.T) {
	server, registry, writers, _, cfg, root := consoleServer(t)
	defer writers.Close()
	cfg.Agents = append(cfg.Agents, config.Agent{OwnerID: config.NewAgentOwnerID(), Name: "Second fixture", B: "local"})
	manager := stats.New(root, registry, server.bus)
	server.SetStats(manager)
	for _, id := range []string{"coder", "second-fixture"} {
		chat, err := registry.Create("fixture", id, "")
		if err != nil {
			t.Fatal(err)
		}
		server.bus.Publish(events.New(events.RunStarted, chat.ID, "fixture-run", map[string]any{}))
		server.bus.Publish(events.New(events.RunStopped, chat.ID, "fixture-run", map[string]any{"reason": "done"}))
	}
	counts := func() [2]int64 {
		return [2]int64{manager.Snapshot(cfg.Agents[0].OwnerID).Agent.Runs, manager.Snapshot(cfg.Agents[1].OwnerID).Agent.Runs}
	}
	for deadline := time.Now().Add(3 * time.Second); counts() != [2]int64{1, 1} && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if before := counts(); before != [2]int64{1, 1} {
		t.Fatalf("fixture run counts=%v", before)
	}
	const path = "/api/stats/second-fixture/clear"
	if got := postConsole(t, server, path, `{"confirm":false}`); got.Code != http.StatusBadRequest || counts() != [2]int64{1, 1} {
		t.Fatalf("unconfirmed response=%d, counts=%v", got.Code, counts())
	}
	if got := postConsole(t, server, path, `{"confirm":true}`); got.Code != http.StatusOK || counts() != [2]int64{1, 0} {
		t.Fatalf("confirmed response=%d, counts=%v", got.Code, counts())
	}
}

func TestAgentHelpAnswersAfterOneFileRead(t *testing.T) {
	server, registry, writers, _, cfg, root := consoleServer(t)
	defer writers.Close()
	skillsRoot := filepath.Join(root, "skills")
	if err := skills.EnsureIncluded(skillsRoot); err != nil {
		t.Fatal(err)
	}
	registry.SetSkillsRoot(skillsRoot)
	path := filepath.ToSlash(filepath.Join(skillsRoot, ".included", "agent_b", "SKILL.md"))
	requests := make(chan struct{}, 2)
	const answer = "Open Settings, Keys and sign-ins, then Add a key or sign-in."
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, req)
			return
		}
		body, _ := io.ReadAll(req.Body)
		raw := string(body)
		w.Header().Set("Content-Type", "text/event-stream")
		if !strings.Contains(raw, `"role":"tool"`) {
			if !strings.Contains(raw, "Read for Agent_b credentials") {
				t.Error("the first request omitted the help skill index")
			}
			if strings.Contains(raw, "A stored key needs its name") {
				t.Error("the first request carried the whole skill")
			}
			args, _ := json.Marshal(map[string]string{"path": path})
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"fixture-help","type":"function","function":{"name":"read_file","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", string(args))
			return
		}
		if !strings.Contains(raw, "A stored key needs its name, origin and key value.") {
			t.Error("the file read lacked the shipped credential instructions")
		}
		requests <- struct{}{}
		fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n", answer)
	}))
	defer model.Close()
	cfg.Context.Accounting = "estimated"
	cfg.Connections[0].BaseURL = model.URL
	template := filepath.Join(root, "prompt.md")
	if err := os.WriteFile(template, []byte("{{tools}}\n{{memory}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	prompt, err := agent.LoadTemplate(template)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := registry.Create("fixture", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	chat.Append(events.Message{ID: "fixture-user", Role: "user", Content: "How do I store a credential?", Category: "history"})
	read := tools.NewFileBoundary().Wrap(tools.NewReadFile(cfg.Tools.ReadFile))
	runner := agent.NewRunner(server.bus, tools.New(read), prompt, server.Connection, server.ConfigSnapshot)
	runner.SetSkillHost(server)
	reason, detail, _ := runner.Run(context.Background(), chat, "fixture")
	messages := chat.MessagesCopy()
	if reason != "done" || chat.ToolCalls["read_file"] != 1 || len(requests) != 1 || messages[len(messages)-1].Content != answer {
		t.Fatalf("completion=%q %q, tool reads=%d, answers=%d", reason, detail, chat.ToolCalls["read_file"], len(requests))
	}
}

func TestTwoNewChatClicksRecordTwoChatsCreated2qd(t *testing.T) {
	server, _, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	for index := 0; index < 2; index++ {
		response := httptest.NewRecorder()
		server.sessions(response, httptest.NewRequest(http.MethodPost, "/api/sessions", strings.NewReader(`{}`)))
		if response.Code != http.StatusCreated {
			t.Fatalf("new chat %d: %d %s", index+1, response.Code, response.Body.String())
		}
	}
	created := -1
	server.app.SetSink(func(kind string, data map[string]any) {
		if kind == events.FeatureUse {
			created, _ = data["chats_created"].(int)
		}
	})
	server.app.SendNow()
	if created != 2 {
		t.Fatalf("chats_created = %d, want 2", created)
	}
}

func TestNewChatUsesMostRecentAnswerWhenDefaultIsUnreachable3dm(t *testing.T) {
	server, _, writers, _, cfg, _ := consoleServer(t)
	defer writers.Close()
	cfg.Connections = append(cfg.Connections, runnableTestConnection("older"), runnableTestConnection("recent"))
	server.checks.RealResult("older", true)
	server.checks.RealResult("recent", true)
	server.checks.RealResult("local", false)

	create := func(body string) string {
		t.Helper()
		response := httptest.NewRecorder()
		server.sessions(response, httptest.NewRequest(http.MethodPost, "/api/sessions", strings.NewReader(body)))
		if response.Code != http.StatusCreated {
			t.Fatalf("new chat: %d %s", response.Code, response.Body.String())
		}
		var created struct {
			Session session.Snapshot
		}
		if err := json.NewDecoder(response.Body).Decode(&created); err != nil {
			t.Fatal(err)
		}
		return created.Session.ConnectionID
	}
	if got := create(`{}`); got != "recent" {
		t.Fatalf("unreachable default selected %q, want recent", got)
	}
	if got := create(`{"connection_id":"local"}`); got != "local" {
		t.Fatalf("explicit selection changed to %q", got)
	}
	server.checks.RealResult("recent", false)
	if got := create(`{}`); got != "older" {
		t.Fatalf("failed alternate selected %q, want older", got)
	}
	server.checks.RealResult("local", true)
	if got := create(`{}`); got != "local" {
		t.Fatalf("answering default selected %q, want local", got)
	}
}

func TestMissingSourceCreatesTheDefaultChat2sc(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	response := httptest.NewRecorder()
	server.sessions(response, httptest.NewRequest(http.MethodPost, "/api/sessions", strings.NewReader(`{"source_session_id":"missing"}`)))
	if response.Code != http.StatusCreated || len(registry.List()) != 1 {
		t.Fatalf("status=%d body=%s chats=%d", response.Code, response.Body, len(registry.List()))
	}
}

func TestStateOmitsAProjectedChatThatDidNotRestore2sc(t *testing.T) {
	server, _, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	state := server.snapshotWithSessions(map[string]projection.Snapshot{"failed": {ID: "failed", Role: "b"}}, false)
	if sessions := state["sessions"].(map[string]projection.Snapshot); len(sessions) != 0 {
		t.Fatalf("failed restore remained in state: %+v", sessions)
	}
}

func consoleServer(t *testing.T) (*Server, *session.Registry, *events.Writers, *memory.Manager, *config.Config, string) {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults(filepath.Join(root, "workspace"))
	cfg.Memory.Dir = filepath.Join(root, "memory")
	cfg.Connections[0] = runnableTestConnection("local")
	cfg.Agents = []config.Agent{{OwnerID: config.NewAgentOwnerID(), Name: "Coder", B: "local", Toolset: config.FullToolset()}}
	bus := events.NewBus()
	writers, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	bus.SetSink(writers.Write)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, bus)
	registry := session.NewRegistry(bus, writers, server.Connection, 40, server.ConfigSnapshot)
	memories := memory.New(root, server.ConfigSnapshot, func(context.Context, string, string) (int, error) { return 0, nil })
	registry.SetMemoryLoader(memories.Load)
	registry.SetAgentMemoryLoader(memories.LoadAgent)
	server.SetRegistry(registry)
	server.SetWorkspaceState(nil, memories)
	server.SetProjection(projection.NewStore(), writers)
	server.operatorState.request = func(*http.Request) error { return nil }
	return server, registry, writers, memories, &cfg, root
}

func TestChatTreeOperationsAreFilesystemOperations(t *testing.T) {
	server, registry, writers, _, _, root := consoleServer(t)
	defer writers.Close()
	chat, err := registry.Create("one", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	if response := postConsole(t, server, "/api/chats/tree", `{"action":"add","name":"Work"}`); response.Code != 200 {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if response := postConsole(t, server, "/api/chats/tree", `{"action":"move","id":"`+chat.ID+`","folder":"Work"}`); response.Code != 200 {
		t.Fatalf("move: %d %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "chats", "Work", "one", "chat.json")); err != nil {
		t.Fatal(err)
	}
	response := postConsole(t, server, "/api/chats/tree", `{"action":"delete","path":"Work"}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "folder must be empty") {
		t.Fatalf("non-empty delete: %d %s", response.Code, response.Body.String())
	}
}

func TestArchiveAndRestoreActionsPersist2xt(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	chat, err := registry.Create("archive me", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"archive", "restore"} {
		response := postConsole(t, server, "/api/chats/tree", `{"action":"`+action+`","id":"`+chat.ID+`"}`)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"archived":`+map[string]string{"archive": "true", "restore": "false"}[action]) {
			t.Fatalf("%s: %d %s", action, response.Code, response.Body.String())
		}
	}
}

func TestChatSearchLocatesTheFirstIdenticalMessageInAnOlderPage(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	chat, err := registry.Create("Search fixture", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	const phrase = "identical search phrase"
	appendMessage := func(run string, message events.Message) {
		server.bus.Publish(events.New(events.MessageAppended, chat.ID, run, map[string]any{"message": message}))
	}
	appendMessage("first", events.Message{ID: "first-user", Role: "user", Content: "Earlier task"})
	server.bus.Publish(events.New(events.ModelRequest, chat.ID, "first", map[string]any{"turn": 1}))
	appendMessage("first", events.Message{ID: "first-answer", Role: "assistant", Turn: 1, Content: phrase})
	for index := 0; index < 110; index++ {
		appendMessage("later", events.Message{ID: fmt.Sprintf("later-%d", index), Role: "user", Content: "Later task"})
	}
	server.bus.Publish(events.New(events.ModelRequest, chat.ID, "later", map[string]any{"turn": 1}))
	appendMessage("later", events.Message{ID: "later-answer", Role: "assistant", Turn: 1, Content: phrase})
	search := httptest.NewRecorder()
	server.chatSearch(search, httptest.NewRequest(http.MethodGet, "/api/chats/search?q=identical", nil))
	var answer struct{ Matches []chats.Match }
	if err := json.Unmarshal(search.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if search.Code != http.StatusOK || len(answer.Matches) != 1 || answer.Matches[0].MessageID != "first-answer" || answer.Matches[0].EntryKey != "turn:first:1" {
		t.Fatalf("status=%d matches=%+v", search.Code, answer.Matches)
	}
	if _, err := server.projector.Snapshot(writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	history := httptest.NewRecorder()
	server.session(history, httptest.NewRequest(http.MethodGet, "/api/sessions/"+chat.ID+"/history?entry_key=turn%3Afirst%3A1", nil))
	var page struct {
		Start, Before, Total int
		Chat                 []projection.ChatEntry
	}
	if err := json.Unmarshal(history.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if history.Code != http.StatusOK || page.Before >= page.Total || len(page.Chat) != firstScreenEntries {
		t.Fatalf("status=%d start=%d before=%d total=%d count=%d", history.Code, page.Start, page.Before, page.Total, len(page.Chat))
	}
	if !slices.ContainsFunc(page.Chat, func(row projection.ChatEntry) bool {
		return row.Key == answer.Matches[0].EntryKey && row.Text == phrase
	}) {
		t.Fatal("the selected history page omitted the exact matched answer")
	}
}

func TestChatMessageSearchFindsOnlyUserAndAssistantMessages2xu(t *testing.T) {
	server, registry, writers, _, cfg, _ := consoleServer(t)
	defer writers.Close()
	roles := []struct{ label, role, content string }{
		{"User words", "user", "the remembered phrase is here"},
		{"Assistant words", "assistant", "I also remembered the phrase"},
		{"Tool words", "tool", "remembered must not escape a tool result"},
	}
	for index, fixture := range roles {
		chat, err := registry.Create(fixture.label, "coder", "")
		if err != nil {
			t.Fatal(err)
		}
		server.bus.Publish(events.New(events.MessageAppended, chat.ID, "run", map[string]any{"message": events.Message{ID: fmt.Sprintf("message-%d", index), Role: fixture.role, Content: fixture.content}}))
		if index == 1 {
			if err := server.chats.Store().SetArchived(chat.ID, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	response := httptest.NewRecorder()
	server.chatSearch(response, httptest.NewRequest(http.MethodGet, "/api/chats/search?q=remembered", nil))
	var answer struct {
		Matches []struct {
			ID, Line string
			Archived bool
		} `json:"matches"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || len(answer.Matches) != 2 {
		t.Fatalf("status=%d answer=%+v", response.Code, answer)
	}
	archived := 0
	for _, match := range answer.Matches {
		if !strings.Contains(strings.ToLower(match.Line), "remembered") {
			t.Fatalf("line=%q", match.Line)
		}
		if match.Archived {
			archived++
		}
		if len([]rune(match.Line)) > 120 {
			t.Fatalf("line is %d characters", len([]rune(match.Line)))
		}
	}
	if archived != 1 {
		t.Fatalf("archived matches=%d", archived)
	}
	one := httptest.NewRecorder()
	server.chatSearch(one, httptest.NewRequest(http.MethodGet, "/api/chats/search?q=r", nil))
	if one.Code != http.StatusOK || !strings.Contains(one.Body.String(), `"matches":[]`) {
		t.Fatalf("one character: %d %s", one.Code, one.Body)
	}
	var sentMu sync.Mutex
	var sent [][]byte
	server.telemetry.transport = func(body []byte) error {
		sentMu.Lock()
		sent = append(sent, append([]byte(nil), body...))
		sentMu.Unlock()
		return nil
	}
	cfg.Telemetry = config.Telemetry{Enabled: true, Endpoint: "https://receiver.invalid/ingest", InstallID: "fixture"}
	server.applyTelemetry(*cfg)
	server.bus.Publish(events.New(events.RunStopped, "main", "run", map[string]any{"reason": "done", "turns": 1}))
	server.telemetry.mu.Lock()
	if state := server.telemetry.state; state != nil {
		state.sender.Flush()
	}
	server.telemetry.mu.Unlock()
	server.applyTelemetry(config.Config{Telemetry: config.Telemetry{Enabled: false}})
	sentMu.Lock()
	defer sentMu.Unlock()
	if len(sent) == 0 {
		t.Fatal("the privacy fixture built no telemetry batch")
	}
	for _, body := range sent {
		if bytes.Contains(bytes.ToLower(body), []byte("remembered")) {
			t.Fatalf("search query reached telemetry: %s", body)
		}
	}
}

func TestReplayChatTreeWithoutWritableStoreIsEmpty(t *testing.T) {
	response := httptest.NewRecorder()
	(&Server{}).chatTree(response, httptest.NewRequest(http.MethodGet, "/api/chats/tree", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"root":""`) || !strings.Contains(response.Body.String(), `"chats":[]`) {
		t.Fatalf("replay chat tree: %d %s", response.Code, response.Body.String())
	}
}

func TestDeleteAllContinuesAfterLockedFolder32m(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows denies deletion of the held file")
	}
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	var chats []*session.Session
	for _, label := range []string{"locked fixture", "other fixture"} {
		chat, err := registry.Create(label, "coder", "")
		if err != nil {
			t.Fatal(err)
		}
		chats = append(chats, chat)
		server.bus.Publish(events.New(events.MessageAppended, chat.ID, "", map[string]any{"message": events.Message{ID: "fixture", Role: "user", Content: "searchable deletion fixture"}}))
	}
	file := filepath.Join(chats[0].Workspace, "external.txt")
	if err := os.WriteFile(file, []byte("held fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	phone := &deletionPhone{delivered: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go server.streamUnitsToDevice(ctx, phone)
	for _, chat := range chats {
		for !phone.saw(`"session_id":"` + chat.ID + `"`) {
			phone.wait(t)
		}
	}
	response := postConsole(t, server, "/api/chats/delete-all", `{"confirm":true}`)
	list := httptest.NewRecorder()
	server.chatTree(list, httptest.NewRequest(http.MethodGet, "/api/chats/tree", nil))
	search := httptest.NewRecorder()
	server.chatSearch(search, httptest.NewRequest(http.MethodGet, "/api/chats/search?q=searchable", nil))
	_, firstOnDisk := os.Stat(file)
	_, secondOnDisk := os.Stat(chats[1].Workspace)
	t.Logf("HTTP %d %s; list %s; search %s; deletion events %d; held file=%t other folder=%t",
		response.Code, response.Body.Bytes(), list.Body.Bytes(), search.Body.Bytes(),
		strings.Count(phone.text(), `"type":"chat.deleted"`), firstOnDisk == nil, secondOnDisk == nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"deleted":2`) ||
		!strings.Contains(response.Body.String(), "in use by another program") ||
		!strings.Contains(response.Body.String(), filepath.Base(chats[0].Workspace)) {
		t.Fatalf("delete-all: %d %s", response.Code, response.Body.String())
	}
	if len(registry.ListEntries()) != 0 || !strings.Contains(list.Body.String(), `"chats":[]`) ||
		strings.Contains(search.Body.String(), "searchable deletion fixture") || firstOnDisk != nil || !os.IsNotExist(secondOnDisk) {
		t.Fatal("delete-all left a chat or lost the locked file")
	}
	deadline := time.Now().Add(2 * time.Second)
	for strings.Count(phone.text(), `"type":"chat.deleted"`) < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if strings.Count(phone.text(), `"type":"chat.deleted"`) != 2 {
		t.Fatal("the device did not receive both deletions")
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	store := chatstore.New(writers.ChatDir())
	for _, id := range []string{"orphan-one", "orphan-two"} {
		dir, err := store.Create(id, id, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "outside-file.txt"), []byte(id), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	journals, err := writers.DurableChatPaths()
	if err != nil || len(journals) != 0 {
		t.Fatalf("deleted chat journals: %v, %v", journals, err)
	}
	cleanup, err := store.Cleanup(map[string]bool{})
	if err != nil || cleanup.Removed != 1 || len(cleanup.Kept) != 2 {
		t.Fatalf("startup cleanup: %+v, %v", cleanup, err)
	}
	if _, err := os.Stat(chats[0].Workspace); !os.IsNotExist(err) {
		t.Fatalf("the deferred folder survived startup: %v", err)
	}
	t.Logf("unmarked folders kept: %s, %s", filepath.Base(cleanup.Kept[0]), filepath.Base(cleanup.Kept[1]))
}

func TestDeleteOneKeepsItsSharedOrChosenWorkspace32m(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	first, err := registry.Create("chat", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := registry.Create("chat", "coder", "")
	if err != nil || first.Workspace == second.Workspace {
		t.Fatalf("automatic folder names collided: %v", err)
	}
	t.Logf("automatic folder names: %s, %s", filepath.Base(first.Workspace), filepath.Base(second.Workspace))
	shared, err := registry.Create("chosen folder", "coder", first.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(first.Workspace, "keep.txt")
	body := []byte("shared fixture")
	if err := os.WriteFile(file, body, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first.ID, shared.ID} {
		response := deleteConsole(t, server, "/api/sessions/"+id)
		if response.Code != http.StatusOK {
			t.Fatalf("delete: %d %s", response.Code, response.Body.String())
		}
		data, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(body, data) {
			t.Fatalf("shared or chosen workspace changed: %v", err)
		}
	}
}

func TestDeleteOneDropsLockedChatFromListAndSearch32m(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows denies deletion of the held file")
	}
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	chat, err := registry.Create("locked fixture", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	server.bus.Publish(events.New(events.MessageAppended, chat.ID, "", map[string]any{"message": events.Message{ID: "fixture", Role: "user", Content: "searchable deletion fixture"}}))
	file := filepath.Join(chat.Workspace, "held.txt")
	if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	response := deleteConsole(t, server, "/api/sessions/"+chat.ID)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "in use by another program") {
		t.Fatalf("single delete: %d %s", response.Code, response.Body.String())
	}
	search := httptest.NewRecorder()
	server.chatSearch(search, httptest.NewRequest(http.MethodGet, "/api/chats/search?q=searchable", nil))
	list := httptest.NewRecorder()
	server.chatTree(list, httptest.NewRequest(http.MethodGet, "/api/chats/tree", nil))
	if !strings.Contains(list.Body.String(), `"chats":[]`) || strings.Contains(search.Body.String(), "searchable deletion fixture") {
		t.Fatal("the locked chat remained visible")
	}
}

func TestDeleteAllChatsRefusesRunningThenRemovesChatFolders2ta(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	first, _ := registry.Create("busy", "coder", "")
	_, _ = registry.Create("idle", "coder", "")
	kept := filepath.Join(first.Workspace, "kept.txt")
	if err := os.WriteFile(kept, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	first.SetRun(session.RunState{Status: "running"})
	response := postConsole(t, server, "/api/chats/delete-all", `{"confirm":true}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "busy is running") || len(registry.List()) != 2 {
		t.Fatalf("refusal: %d %s", response.Code, response.Body.String())
	}
	first.SetRun(session.RunState{Status: "idle"})
	response = postConsole(t, server, "/api/chats/delete-all", `{"confirm":true}`)
	if response.Code != 200 || len(registry.List()) != 0 {
		t.Fatalf("delete: %d %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(kept); !os.IsNotExist(err) {
		t.Fatalf("chat folder content remains: %v", err)
	}
}

// Item 2hq (v1.6.2): intentional deletion of an already-closed chat removes
// the chat, while what it produced elsewhere stays.
func TestDeletingAClosedChatRemovesItAndKeepsWhatItProduced(t *testing.T) {
	server, registry, writers, memories, cfg, root := consoleServer(t)
	defer writers.Close()
	workspaceFile := filepath.Join(cfg.Workspace, "kept.txt")
	exchangeFile := filepath.Join(root, "exchange", "kept.txt")
	evidenceFile := filepath.Join(root, "logs", "evidence", "kept.jsonl")
	for _, path := range []string{workspaceFile, exchangeFile, evidenceFile} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	item, err := registry.Create("delete me", "coder", cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	path, _, err := memories.NoteAgent("coder", "drop poisoned preference")
	if err != nil {
		t.Fatal(err)
	}
	server.bus.Publish(events.New(events.MemoryNoted, item.ID, "", map[string]any{"path": path, "note": "drop poisoned preference", "target": "agent", "agent_id": "coder"}))
	if _, _, err := writers.RotateSession(item.ID); err != nil {
		t.Fatal(err)
	}
	if err := registry.Close(item.ID); err != nil {
		t.Fatal(err)
	}
	projected, err := server.projector.Snapshot(writers.SessionCursors())
	if err != nil || projected[item.ID].ID != item.ID {
		t.Fatalf("projector seed=%+v err=%v", projected, err)
	}
	result := deleteConsole(t, server, "/api/sessions/main")
	if result.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", result.Code, result.Body)
	}
	if !strings.Contains(result.Body.String(), `"jsonl_files":2`) {
		t.Fatalf("delete did not report what it removed: %s", result.Body)
	}
	if _, ok := registry.Get(item.ID); ok {
		t.Fatal("registry entry survived")
	}
	if matches, _ := filepath.Glob(filepath.Join(root, "logs", "main-*.jsonl")); len(matches) != 0 {
		t.Fatalf("session logs=%v", matches)
	}
	if projected, err := server.projector.Snapshot(writers.SessionCursors()); err != nil || len(projected) != 0 {
		t.Fatalf("projector residue=%+v err=%v", projected, err)
	}
	// The agent's memory note is one of the things that is NOT the chat.
	if value, _ := memories.ReadAgent("coder"); !strings.Contains(value, "drop poisoned preference") {
		t.Fatalf("the agent memory note did not survive the chat: %q", value)
	}
	for _, path := range []string{workspaceFile, exchangeFile, evidenceFile} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("kept path %s: %v", path, err)
		}
	}
}

func TestFlushMemoryNamesAndClearsAgentAndWorkspaceLayers(t *testing.T) {
	server, registry, writers, memories, cfg, _ := consoleServer(t)
	defer writers.Close()
	item, err := registry.Create("main", "coder", cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := memories.Note(cfg.Workspace, "workspace fact"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := memories.NoteAgent("coder", "operator preference"); err != nil {
		t.Fatal(err)
	}
	preview := postConsole(t, server, "/api/agents/coder/memory/flush", `{"workspace":"`+strings.ReplaceAll(cfg.Workspace, `\`, `\\`)+`","confirm":false}`)
	if preview.Code != http.StatusOK || !strings.Contains(preview.Body.String(), `"agent_entries":1`) || !strings.Contains(preview.Body.String(), `"workspace_entries":1`) {
		t.Fatalf("preview status=%d body=%s", preview.Code, preview.Body)
	}
	result := postConsole(t, server, "/api/agents/coder/memory/flush", `{"workspace":"`+strings.ReplaceAll(cfg.Workspace, `\`, `\\`)+`","confirm":true}`)
	if result.Code != http.StatusOK {
		t.Fatalf("flush status=%d body=%s", result.Code, result.Body)
	}
	if workspace, _ := memories.Read(cfg.Workspace); workspace != "" {
		t.Fatalf("workspace memory=%q", workspace)
	}
	if agent, _ := memories.ReadAgent("coder"); agent != "" {
		t.Fatalf("agent memory=%q", agent)
	}
	if snapshot := item.Snapshot(); snapshot.MemoryContent != "" || snapshot.AgentMemoryContent != "" {
		t.Fatalf("session memory=%+v", snapshot)
	}
}

// Item 2py CHECKS 1 and 5: delete on an open chat and on a chat mid-run is one act
// (the run stops, the chat closes, it is deleted), and afterwards the planted words
// are nowhere under the data root, while the memory note the chat made is kept.
func TestDeleteDeletesOpenAndRunningChatsAndLeavesNoCopy2py(t *testing.T) {
	modelRequestStarted := make(chan struct{})
	modelRequestDone := make(chan struct{})
	modelRequestRelease := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			close(modelRequestStarted)
			defer close(modelRequestDone)
			select {
			case <-r.Context().Done():
			case <-modelRequestRelease: // the fixture owns and drains its held response
			}
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"test-model"}]}`)
	}))
	defer model.Close()
	server, registry, writers, memories, cfg, root := consoleServer(t)
	defer writers.Close()
	cfg.Connections[0].BaseURL = model.URL
	prompt := filepath.Join(root, "system.md")
	if err := os.WriteFile(prompt, []byte("system"), 0o600); err != nil {
		t.Fatal(err)
	}
	renderer, err := agent.LoadTemplate(prompt)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(server.bus, tools.New(), renderer, server.Connection, server.ConfigSnapshot)
	scheduler := agent.NewScheduler(runner, registry, server.bus, server.ConfigSnapshot)
	server.SetRuntime(scheduler, runner, renderer)
	open, err := registry.Create("open chat", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	server.bus.Publish(events.New(events.MessageAppended, open.ID, "", map[string]any{"message": map[string]any{"id": "m-planted", "role": "user", "content": "PLANTED-2py-OPEN words"}}))
	path, _, err := memories.Note(cfg.Workspace, "keep project fact")
	if err != nil {
		t.Fatal(err)
	}
	server.bus.Publish(events.New(events.MemoryNoted, open.ID, "", map[string]any{"path": path, "note": "keep project fact", "target": "workspace", "agent_id": "coder"}))
	if response := deleteConsole(t, server, "/api/sessions/"+open.ID); response.Code != http.StatusOK {
		t.Fatalf("open delete status=%d body=%s", response.Code, response.Body)
	}
	if _, err := os.Stat(open.Workspace); !os.IsNotExist(err) {
		t.Fatalf("page delete left chat folder: %v", err)
	}
	running, err := registry.Create("running chat", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scheduler.Submit(context.Background(), running.ID, "PLANTED-2py-RUNNING words"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); !running.IsRunning(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the run never started")
		}
	}
	select {
	case <-modelRequestStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the model request never opened")
	}
	if response := deleteConsole(t, server, "/api/sessions/"+running.ID); response.Code != http.StatusOK {
		t.Fatalf("running delete status=%d body=%s", response.Code, response.Body)
	}
	if _, err := os.Stat(running.Workspace); !os.IsNotExist(err) {
		t.Fatalf("running delete left chat folder: %v", err)
	}
	close(modelRequestRelease)
	select {
	case <-modelRequestDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the model request remained open after chat deletion")
	}
	for _, id := range []string{open.ID, running.ID} {
		if _, ok := registry.Get(id); ok {
			t.Fatalf("chat %s survived", id)
		}
	}
	found := []string{}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			if data, readErr := os.ReadFile(path); readErr == nil && (bytes.Contains(data, []byte("PLANTED-2py-OPEN")) || bytes.Contains(data, []byte("PLANTED-2py-RUNNING"))) {
				found = append(found, path)
			}
		}
		return nil
	})
	if len(found) != 0 {
		t.Fatalf("the deleted chats survive in %v", found)
	}
	if value, _ := memories.Read(cfg.Workspace); !strings.Contains(value, "keep project fact") {
		t.Fatalf("the memory note was not kept: %q", value)
	}
}

func TestHeadlessDeleteRemovesScratchButNotOutsideWorkspace2ta(t *testing.T) {
	server, registry, writers, _, cfg, _ := consoleServer(t)
	defer writers.Close()
	scratch, err := registry.Create("scratch", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	outside, err := registry.Create("outside", "coder", cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	proof := filepath.Join(cfg.Workspace, "proof.txt")
	if err := os.MkdirAll(cfg.Workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(proof, []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := server.DeleteChatHeadless(scratch.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(scratch.Workspace); !os.IsNotExist(err) {
		t.Fatalf("scratch remains: %v", err)
	}
	if err := server.DeleteChatHeadless(outside.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(proof); err != nil || string(got) != "unchanged" {
		t.Fatalf("outside workspace = %q, %v", got, err)
	}
}

func deleteConsole(t *testing.T, server *Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodDelete, path, nil)
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}

func postConsole(t *testing.T, server *Server, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}

// Item 2py CHECK 3, the PC's side: a paired phone is told the chat was deleted, on
// the stream it already receives, and a phone that reconnects is not sent it again.
func TestAPairedPhoneIsToldADeletion2py(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	item, err := registry.Create("phone chat", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Close(item.ID); err != nil {
		t.Fatal(err)
	}
	phone := &deletionPhone{delivered: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go server.streamUnitsToDevice(ctx, phone)
	// Delivery of the initial snapshot is the actual readiness boundary. A
	// 100ms sleep raced the snapshot's journal read on loaded Windows and left
	// chat.json open when deletion began.
	phone.wait(t)
	if response := deleteConsole(t, server, "/api/sessions/"+item.ID); response.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", response.Code, response.Body)
	}
	for deadline := time.Now().Add(2 * time.Second); !phone.saw(`"chat.deleted"`) || !phone.saw(item.ID); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the phone was not told: %s", phone.text())
		}
	}
	again := &deletionPhone{delivered: make(chan struct{}, 1)}
	reconnect, stop := context.WithCancel(context.Background())
	go server.streamUnitsToDevice(reconnect, again)
	again.wait(t)
	stop()
	if again.saw(item.ID) {
		t.Fatal("a reconnecting phone was sent the deleted chat")
	}
}

type deletionPhone struct {
	mu        sync.Mutex
	units     []string
	delivered chan struct{}
}

func (d *deletionPhone) Deliver(plaintext []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.units = append(d.units, string(plaintext))
	select {
	case d.delivered <- struct{}{}:
	default:
	}
	return nil
}
func (d *deletionPhone) Notify(string, string, string) error { return nil }
func (d *deletionPhone) text() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.units, "\n")
}
func (d *deletionPhone) saw(fragment string) bool { return strings.Contains(d.text(), fragment) }
func (d *deletionPhone) wait(t *testing.T) {
	t.Helper()
	select {
	case <-d.delivered:
	case <-time.After(2 * time.Second):
		t.Fatal("phone stream did not deliver its initial unit")
	}
}

func TestChatPermissionsRequiresVerifiedLocalUser3bm(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	chat, err := registry.Create("permission test", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	server.operatorState.request = func(*http.Request) error { return fmt.Errorf("not the operator") }
	response := postConsole(t, server, "/api/sessions/"+chat.ID+"/permissions", `{"permissions":"skip"}`)
	if response.Code != http.StatusForbidden || chat.Permissions() != "ask" {
		t.Fatalf("unverified permission change: %d", response.Code)
	}
}
