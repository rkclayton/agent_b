package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/session"
	workspaceinfo "harness/internal/workspace"
)

func TestNewSessionsUseScratchOrARegisteredRepository308(t *testing.T) {
	root, data, logs := t.TempDir(), t.TempDir(), t.TempDir()
	bound := filepath.Join(root, "repo")
	if err := os.MkdirAll(bound, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bound, "AGENTS.md"), []byte("project route rule"), 0o644); err != nil {
		t.Fatal(err)
	}
	policy := []byte(`{"version":1,"approval_mode":"all","default_toolset":["shell"]}`)
	policyPath := filepath.Join(bound, ".agentb", "policy.json")
	if err := os.MkdirAll(filepath.Dir(policyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(policyPath, policy, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(filepath.Join(root, "default"))
	cfg.Connections = []config.Connection{{ID: "main", Label: "Main", BaseURL: "http://127.0.0.1:8000", Model: "test-model", Context: config.Context{NCtx: 32768, ReserveOutput: 8192}, Capabilities: config.Capabilities{Streaming: true, ToolCalls: true, OverflowBehavior: "error"}}}
	cfg.Agents = []config.Agent{{Name: "Main", B: "main", Toolset: config.FullToolset()}}
	bus := events.NewBus()
	writers, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	server := newTestServer(t, &cfg, filepath.Join(data, "harness.json"), root, RuntimeRoots{Data: data, Workspace: cfg.Workspace}, bus)
	memories := memory.New(data, server.ConfigSnapshot, func(context.Context, string, string) (int, error) { return 0, nil })
	workspaces := workspaceinfo.New(data, memories.Path)
	registry := session.NewRegistry(bus, writers, server.Connection, 40, server.ConfigSnapshot)
	registry.SetMemoryLoader(memories.Load)
	registry.SetAgentMemoryLoader(memories.LoadAgent)
	registry.SetWorkspaceManager(workspaces)
	registry.SetDataRoot(data)
	server.SetRegistry(registry)
	server.SetWorkspaceState(workspaces, memories)

	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		request := httptest.NewRequest(method, path, bytes.NewReader(raw))
		request.Header.Set("Content-Type", "application/json")
		authorizeMutation(request, server)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response
	}
	legacy := call(http.MethodPost, "/api/sessions", map[string]any{"connection_id": "main", "workspace": bound})
	if legacy.Code != http.StatusBadRequest {
		t.Fatalf("legacy folder create %d %s", legacy.Code, legacy.Body.String())
	}
	created := call(http.MethodPost, "/api/sessions", map[string]any{"connection_id": "main"})
	if created.Code != 201 {
		t.Fatalf("create %d %s", created.Code, created.Body.String())
	}
	var response struct {
		Session session.Snapshot `json:"session"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !response.Session.Scratch || response.Session.WorkspaceDir == filepath.Clean(bound) || len(response.Session.ProjectFiles) != 0 {
		t.Fatalf("session=%+v", response.Session)
	}
	registered := call(http.MethodPost, "/api/repositories", map[string]any{"path": bound})
	if registered.Code != http.StatusOK {
		t.Fatalf("register: %d %s", registered.Code, registered.Body.String())
	}
	boundChat := call(http.MethodPost, "/api/sessions", map[string]any{"repository": bound})
	if boundChat.Code != http.StatusCreated {
		t.Fatalf("repository chat: %d %s", boundChat.Code, boundChat.Body.String())
	}
	if bytes.Contains(boundChat.Body.Bytes(), []byte("repo_policy")) {
		t.Fatal("a folder file installed a chat policy")
	}
	if actual, err := os.ReadFile(policyPath); err != nil || !bytes.Equal(actual, policy) {
		t.Fatalf("the old folder file changed: %v", err)
	}
	var repositoryResponse struct {
		Session session.Snapshot `json:"session"`
	}
	if err := json.Unmarshal(boundChat.Body.Bytes(), &repositoryResponse); err != nil {
		t.Fatal(err)
	}
	if repositoryResponse.Session.Scratch || !session.SamePath(repositoryResponse.Session.WorkspaceDir, bound) || len(repositoryResponse.Session.ProjectFiles) != 1 {
		t.Fatalf("repository session: %+v", repositoryResponse.Session)
	}

	t.Run("OpenChatLocation394", func(t *testing.T) {
		const route = "/api/open-folder/chat"
		opened := ""
		server.openFile = func(p string) error { opened = p; return nil }
		for _, chat := range []session.Snapshot{response.Session, repositoryResponse.Session} {
			if got := call(http.MethodPost, route, map[string]string{"session_id": chat.ID}); got.Code != 204 || !session.SamePath(opened, chat.WorkspaceDir) {
				t.Fatalf("open %q: %d %s", opened, got.Code, got.Body)
			}
		}
		opened = ""
		if got := call(http.MethodPost, route, map[string]string{"session_id": response.Session.ID, "path": bound}); got.Code != 400 || opened != "" {
			t.Fatal("path accepted")
		}
		child := filepath.Join(bound, "child")
		if err := os.Mkdir(child, 0755); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ id, dir, want string }{
			{"own", bound, filepath.Join(bound, "AGENTS.md")},
			{"inherited", child, filepath.Join(bound, "AGENTS.md")},
			{"none", root, ""},
			{"alternate", child, filepath.Join(child, "AGENT_B.md")},
		} {
			if tc.id == "alternate" {
				if err := os.WriteFile(tc.want, []byte("alternate"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			saved := repositoryResponse.Session
			saved.ID, saved.Workspace, saved.WorkspaceDir = tc.id, tc.dir, tc.dir
			item, err := registry.Restore(saved)
			if err != nil {
				t.Fatal(err)
			}
			for _, action := range []string{"path", "open"} {
				opened = ""
				got := call(http.MethodPost, route, map[string]string{"session_id": item.ID, "instructions": action})
				if action == "path" {
					var body map[string]string
					if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &body) != nil || body["path"] != tc.want || opened != "" {
						t.Fatalf("%s lookup: %d %s", tc.id, got.Code, got.Body)
					}
				} else if opened != tc.want || tc.want != "" && got.Code != 204 || tc.want == "" && got.Code != 404 {
					t.Fatalf("%s open: %d %s %s", tc.id, got.Code, opened, got.Body)
				}
			}
		}
		opened = ""
		moved := bound + "-moved"
		if err := os.Rename(bound, moved); err != nil {
			t.Fatal(err)
		}
		defer os.Rename(moved, bound)
		if got := call(http.MethodPost, route, map[string]string{"session_id": repositoryResponse.Session.ID}); got.Code != 404 || !strings.Contains(got.Body.String(), "Folder not found:") || opened != "" {
			t.Fatalf("missing: %d %s", got.Code, got.Body)
		}
	})
	history := repositoryResponse.Session
	history.ID, history.Role = "old-history", "c"
	if _, err := registry.Restore(history); err != nil {
		t.Fatal(err)
	}
	for _, request := range []struct {
		path string
		body any
	}{
		{"/api/sessions/old-history/reset", nil},
		{"/api/sessions/old-history/messages/drop-last", nil},
		{"/api/sessions/old-history/result-label", nil},
		{"/api/sessions/old-history/rebind", nil},
	} {
		result := call(http.MethodPost, request.path, request.body)
		if result.Code != http.StatusConflict || !bytes.Contains(result.Body.Bytes(), []byte("read-only history")) {
			t.Errorf("%s: %d %s", request.path, result.Code, result.Body.String())
		}
	}
	if result := call(http.MethodPost, "/api/file-undo", map[string]any{"session_id": "old-history", "run_id": "r1", "confirm": true}); result.Code != http.StatusMethodNotAllowed {
		t.Errorf("file changes POST: %d", result.Code)
	}
	listed := call(http.MethodGet, "/api/workspaces", nil)
	var known []workspaceinfo.Entry
	if err := json.Unmarshal(listed.Body.Bytes(), &known); err != nil {
		t.Fatal(err)
	}
	if listed.Code != 200 || len(known) != 1 {
		t.Fatalf("workspaces %d %s", listed.Code, listed.Body.String())
	}
	want, err := os.Stat(bound)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.Stat(known[0].Dir)
	if err != nil || !os.SameFile(got, want) {
		t.Fatalf("known workspace %q does not name the registered folder %q: %v", known[0].Dir, bound, err)
	}
	if strings.HasPrefix(known[0].Dir, filepath.Join(data, "scratch")) {
		t.Fatalf("scratch folder survived known-folder filter: %+v", known)
	}
	if _, _, err := memories.NoteAgent("main", "transient ping output"); err != nil {
		t.Fatal(err)
	}
	withMemory := call(http.MethodPost, "/api/sessions", map[string]any{"agent_id": "main"})
	if withMemory.Code != http.StatusCreated || !bytes.Contains(withMemory.Body.Bytes(), []byte("transient ping output")) {
		t.Fatalf("session did not load agent memory: %d %s", withMemory.Code, withMemory.Body.String())
	}
	// Reproduce production: the durable line is gone while an older session
	// still projects it. The browser request must reconcile that stale view,
	// not turn the already-completed deletion into a bare 404.
	if removed, err := memories.RemoveAgent("main", "transient ping output"); err != nil || !removed {
		t.Fatalf("fixture remove=%t err=%v", removed, err)
	}
	removed := call(http.MethodPost, "/api/agent-memory/remove", map[string]any{"agent_id": "main", "note": "transient ping output", "confirm": true})
	if removed.Code != http.StatusOK || !bytes.Contains(removed.Body.Bytes(), []byte(`"already_absent":true`)) {
		t.Fatalf("agent memory remove %d %s", removed.Code, removed.Body.String())
	}
	remaining, err := memories.ReadAgent("main")
	if err != nil || strings.Contains(remaining, "transient ping output") {
		t.Fatalf("remaining=%q err=%v", remaining, err)
	}
	fresh := call(http.MethodPost, "/api/sessions", map[string]any{"agent_id": "main"})
	if fresh.Code != http.StatusCreated || bytes.Contains(fresh.Body.Bytes(), []byte("transient ping output")) {
		t.Fatalf("fresh session retained removed agent memory: %d %s", fresh.Code, fresh.Body.String())
	}
	protected := call(http.MethodPost, "/api/sessions", map[string]any{"agent_id": "main", "repository": data})
	if protected.Code != http.StatusBadRequest {
		t.Fatalf("protected folder: %d %s", protected.Code, protected.Body.String())
	}
	newBound := call(http.MethodPost, "/api/sessions", map[string]any{"agent_id": "main", "folder": bound})
	if newBound.Code != http.StatusCreated {
		t.Fatalf("selected folder: %d %s", newBound.Code, newBound.Body.String())
	}
	var createdBody struct {
		Session session.Snapshot `json:"session"`
	}
	if err := json.Unmarshal(newBound.Body.Bytes(), &createdBody); err != nil {
		t.Fatal(err)
	}
	item, found := registry.Get(createdBody.Session.ID)
	if !found {
		t.Fatal("bound chat disappeared")
	}
	location, scratch := item.WorkspaceLocation()
	if scratch || !session.SamePath(location, bound) {
		t.Fatalf("workspace=%q scratch=%v", location, scratch)
	}
	if _, err := registry.BeginSubmission(item.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, prepared, err := item.PrepareProject(); err != nil {
		t.Fatalf("preparing the selected project: prepared=%t err=%v", prepared, err)
	}
	connection, _ := server.Connection("main")
	template := filepath.Join(root, "prompt.txt")
	if err := os.WriteFile(template, []byte("Folder: {{folder}}\n{{project}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	renderer, err := agent.LoadTemplate(template)
	if err != nil {
		t.Fatal(err)
	}
	prompt := renderer.RenderMemoryParts(connection, item, nil, item.ProjectBlock)
	if !strings.Contains(prompt, location) || !strings.Contains(prompt, "project route rule") {
		t.Fatalf("the selected folder and instructions did not reach the prompt: %q", prompt)
	}
	item.EndSubmission()
	if result := call(http.MethodDelete, "/api/repositories", map[string]string{"path": bound}); result.Code != http.StatusOK {
		t.Fatalf("remove folder: %d %s", result.Code, result.Body.String())
	}
	if _, err := registry.BeginSubmission(item.ID, false); err == nil || !strings.Contains(err.Error(), "access to this folder was removed") {
		t.Fatalf("removed folder still accepts messages: %v", err)
	}
	if result := call(http.MethodDelete, "/api/sessions/"+item.ID, nil); result.Code != http.StatusOK {
		t.Fatalf("delete chat: %d %s", result.Code, result.Body.String())
	}
	kept, err := os.ReadFile(filepath.Join(bound, "AGENTS.md"))
	if err != nil || string(kept) != "project route rule" {
		t.Fatalf("chosen folder changed after delete: %q %v", kept, err)
	}
}

// Item 30q: an install the after-run pass ran on. Its store file is left alone and never
// opened, the notes it wrote load and list byte-for-byte and delete like any note, its
// saved settings load without an error and are not written back, and its routes are gone.
func TestAnUpgradedInstallKeepsTheAfterRunPassesNotesAndLeavesItsStore30q(t *testing.T) {
	root, data, logs := t.TempDir(), t.TempDir(), t.TempDir()
	cfg := config.Defaults(filepath.Join(root, "default"))
	cfg.Connections = []config.Connection{runnableTestConnection("main")}
	cfg.Agents = []config.Agent{{Name: "Main", B: "main", Toolset: config.FullToolset()}}
	configPath := filepath.Join(data, "harness.json")
	if err := cfg.Save(configPath); err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	raw, _ := os.ReadFile(configPath)
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	saved["reflection"] = map[string]any{"floor": map[string]any{"model_calls": 5, "tool_calls": 4}}
	raw, _ = json.MarshalIndent(saved, "", "  ")
	if err := os.WriteFile(configPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, _, _, err := config.LoadWithRoots(configPath, filepath.Join(root, "absent.json"), data)
	if err != nil {
		t.Fatalf("saved settings with the pass's keys did not load: %v", err)
	}
	if err := loaded.Save(configPath); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(configPath); bytes.Contains(again, []byte(`"reflection"`)) {
		t.Fatalf("the pass's settings were written back: %s", again)
	}

	store := filepath.Join(data, "reflection", "reflection.db")
	if err := os.MkdirAll(filepath.Dir(store), 0o700); err != nil {
		t.Fatal(err)
	}
	storeBytes := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte{0x5a}, 4080)...)
	if err := os.WriteFile(store, storeBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(store, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	tagged := "2026-09-27 the installer rejects a workspace whose leaf it does not know [reflection: unconfirmed, run: r12]"
	confirmed := "2026-09-28 PowerShell 7 is the shell here [reflection: confirmed 2026-09-29, run: r14]"
	ordinary := "2026-09-30 an ordinary note [scope: user, run: r3]"
	shared := "- " + tagged + "\n- " + confirmed + "\n- " + ordinary + "\n"
	machine := "- 2026-09-27 the interpreters live under Program Files [reflection: unconfirmed, run: r2]\n"
	if err := os.MkdirAll(filepath.Join(data, "memory"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "memory", "user.md"), []byte(shared), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "memory", "machine.md"), []byte(machine), 0o600); err != nil {
		t.Fatal(err)
	}

	bus := events.NewBus()
	writers, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	server := newTestServer(t, loaded, configPath, root, RuntimeRoots{Data: data, Workspace: loaded.Workspace}, bus)
	memories := memory.New(data, server.ConfigSnapshot, func(context.Context, string, string) (int, error) { return 0, nil })
	if got := memories.SharedPath(); got != filepath.Join(data, "memory", "user.md") {
		t.Fatalf("the shared layer is %q", got)
	}
	workspaces := workspaceinfo.New(data, memories.Path)
	registry := session.NewRegistry(bus, writers, server.Connection, 40, server.ConfigSnapshot)
	registry.SetMemoryLoader(memories.Load)
	registry.SetAgentMemoryLoader(memories.LoadAgent)
	registry.SetMachineMemoryLoader(memories.LoadMachine)
	registry.SetWorkspaceManager(workspaces)
	server.SetRegistry(registry)
	server.SetWorkspaceState(workspaces, memories)
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var encoded []byte
		if body != nil {
			encoded, _ = json.Marshal(body)
		}
		request := httptest.NewRequest(method, path, bytes.NewReader(encoded))
		request.Header.Set("Content-Type", "application/json")
		authorizeMutation(request, server)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response
	}
	for _, gone := range []string{"/api/reflection", "/api/reflection-notes"} {
		if answer := call(http.MethodGet, gone, nil); answer.Code != http.StatusNotFound {
			t.Errorf("%s still answers: %d %s", gone, answer.Code, answer.Body.String())
		}
	}
	created := call(http.MethodPost, "/api/sessions", map[string]any{"agent_id": "main"})
	var response struct {
		Session session.Snapshot `json:"session"`
	}
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &response) != nil {
		t.Fatalf("create %d %s", created.Code, created.Body.String())
	}
	// Listed exactly as written: the page builds its rows from these lines.
	for _, line := range []string{tagged, confirmed, ordinary} {
		if !strings.Contains(response.Session.AgentMemoryContent, "- "+line+"\n") && !strings.HasSuffix(response.Session.AgentMemoryContent, "- "+line) {
			t.Errorf("the memory listing does not hold %q: %q", line, response.Session.AgentMemoryContent)
		}
	}
	if body, _ := os.ReadFile(filepath.Join(data, "memory", "user.md")); string(body) != shared {
		t.Fatalf("starting changed the shared layer: %q", body)
	}
	if body, _ := os.ReadFile(filepath.Join(data, "memory", "machine.md")); string(body) != machine {
		t.Fatalf("starting changed the machine layer: %q", body)
	}
	// Deletable the way any note is: the route the page's Remove button calls.
	note := strings.TrimPrefix(tagged, "2026-09-27 ")
	removed := call(http.MethodPost, "/api/agent-memory/remove", map[string]any{"agent_id": "main", "note": note, "confirm": true})
	if removed.Code != http.StatusOK || !bytes.Contains(removed.Body.Bytes(), []byte(`"removed":true`)) {
		t.Fatalf("remove %d %s", removed.Code, removed.Body.String())
	}
	if body, _ := os.ReadFile(filepath.Join(data, "memory", "user.md")); string(body) != "- "+confirmed+"\n- "+ordinary+"\n" {
		t.Fatalf("removing one note changed the others: %q", body)
	}
	server.Close()
	if body, err := os.ReadFile(store); err != nil || !bytes.Equal(body, storeBytes) {
		t.Fatalf("the store file changed: %v", err)
	}
	if info, err := os.Stat(store); err != nil || !info.ModTime().Equal(stamp) {
		t.Fatalf("the store file was touched: %v %v", info.ModTime(), err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(store)); len(entries) != 1 {
		t.Fatalf("something was written beside the store: %v", entries)
	}
}
