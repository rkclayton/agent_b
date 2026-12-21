package web

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

// Item 3bz: an agent has one default model and a list of models it is offered on. Settings
// sets the default and the ticks; removing a default model moves its agents to the model he
// picked, or leaves them with no model; a chat started or switched onto an agent is on its
// default, and a model picked in the chat stays with that chat only.
func TestAnAgentHasADefaultModelAndIsOfferedOnOthers3bz(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Connections = []config.Connection{runnableTestConnection("a"), runnableTestConnection("b"), runnableTestConnection("c")}
	cfg.Agents = []config.Agent{{Name: "agent_b", B: "a", Toolset: config.FullToolset()}, {Name: "Coder", B: "b", Toolset: config.FullToolset()}}
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, _, _, err := config.LoadWithTemplate(path, path)
	if err != nil {
		t.Fatal(err)
	}
	coder, _ := loaded.Agent("coder")
	if coder.ModelAssignment == nil || coder.ModelAssignment.ConnectionID != "b" || !slices.Equal(coder.Models, []string{"b"}) {
		t.Fatalf("an old config's binding is not the default and only tick: %+v %v", coder.ModelAssignment, coder.Models)
	}
	server := newTestServer(t, loaded, path, root, RuntimeRoots{Application: root, Data: root, Workspace: root}, events.NewBus())
	writers, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	registry := session.NewRegistry(events.NewBus(), writers, server.Connection, 1, server.ConfigSnapshot)
	server.SetRegistry(registry)
	post := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/agents", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		authorizeMutation(request, server)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response
	}
	agentOf := func(id string) config.Agent {
		agent, ok := server.ConfigSnapshot().Agent(id)
		if !ok {
			t.Fatalf("agent %s is gone", id)
		}
		return *agent
	}

	// Add agent asks for a name and a default model; an unknown model is refused
	if response := post(`{"action":"add","name":"Writer","default_model":"nope"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("an unknown default was accepted: %d %s", response.Code, response.Body)
	}
	if response := post(`{"action":"add","name":"Writer","default_model":"c"}`); response.Code != http.StatusOK {
		t.Fatalf("add: %d %s", response.Code, response.Body)
	}
	writer := ""
	for _, agent := range server.ConfigSnapshot().Agents {
		if agent.Name == "Writer" {
			writer = agent.StableID()
			if agent.ModelAssignment.ConnectionID != "c" || !slices.Equal(agent.Models, []string{"c"}) {
				t.Fatalf("a new agent is not on its default: %+v %v", agent.ModelAssignment, agent.Models)
			}
		}
	}
	// ticks offer the agent other models; the default always stays first
	if response := post(`{"action":"update","id":"coder","models":["a"]}`); response.Code != http.StatusOK {
		t.Fatalf("ticks: %d %s", response.Code, response.Body)
	}
	if got := agentOf("coder").Models; !slices.Equal(got, []string{"b", "a"}) {
		t.Fatalf("offered on %v, want [b a]", got)
	}
	if response := post(`{"action":"update","id":"coder","default_model":"a"}`); response.Code != http.StatusOK || agentOf("coder").ModelAssignment.ConnectionID != "a" {
		t.Fatalf("default change: %d %s", response.Code, response.Body)
	}

	// a new chat starts on the default; a model picked in it stays with that chat only
	first, err := registry.CreateOperatorRole("", "coder", "", "b")
	if err != nil {
		t.Fatal(err)
	}
	if got := first.Snapshot().ConnectionID; got != "a" {
		t.Fatalf("a new chat started on %s, want the default a", got)
	}
	if _, err := registry.SetChatModel(first.ID, "b"); err != nil {
		t.Fatal(err)
	}
	second, err := registry.CreateOperatorLike(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := second.Snapshot().ConnectionID; got != "a" || first.Snapshot().ConnectionID != "b" || agentOf("coder").ModelAssignment.ConnectionID != "a" {
		t.Fatalf("chat model leaked: first=%s second=%s default=%s", first.Snapshot().ConnectionID, got, agentOf("coder").ModelAssignment.ConnectionID)
	}
	// picking an agent puts the chat on that agent's default
	if err := registry.SetAgent(first.ID, writer); err != nil {
		t.Fatal(err)
	}
	if got := first.Snapshot(); got.ConnectionID != "c" || got.ModelOverride {
		t.Fatalf("switched to Writer on %s override=%t, want its default c", got.ConnectionID, got.ModelOverride)
	}
	for _, id := range []string{first.ID, second.ID} {
		if err := registry.Close(id); err != nil {
			t.Fatal(err)
		}
	}

	remove := func(id, query string) {
		response := httptest.NewRecorder()
		server.connection(response, httptest.NewRequest(http.MethodDelete, "/api/connections/"+id+query, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("remove %s: %d %s", id, response.Code, response.Body)
		}
	}
	// removing a default: once moving its agents to the model he picked
	remove("c", "?replacement=a")
	if got := agentOf(writer); got.ModelAssignment.ConnectionID != "a" || !slices.Equal(got.Models, []string{"a"}) {
		t.Fatalf("Writer was not moved to a: %+v %v", got.ModelAssignment, got.Models)
	}
	// and once with Remove anyway: the agents read "no model", and nothing is refused
	remove("a", "")
	for _, id := range []string{"coder", writer} {
		if got := agentOf(id); got.ModelAssignment == nil || got.ModelAssignment.ConnectionID != "" || slices.Contains(got.Models, "a") {
			t.Fatalf("%s after Remove anyway: %+v %v", id, got.ModelAssignment, got.Models)
		}
	}
	if _, found := server.ConfigSnapshot().AgentConnection("coder", "b"); found {
		t.Fatal("an agent with no model still resolves a model")
	}
	saved, _, _, err := config.LoadWithTemplate(path, path)
	if err != nil {
		t.Fatal(err)
	}
	if agent, _ := saved.Agent("coder"); agent.ModelAssignment == nil || agent.ModelAssignment.ConnectionID != "" {
		t.Fatalf("no model did not survive a reload: %+v", agent.ModelAssignment)
	}
}
