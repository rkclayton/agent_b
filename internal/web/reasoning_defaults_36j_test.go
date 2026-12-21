package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/modelinstall"
)

// a server whose only connection is an existing one with reasoning not kept between turns
func reasoningServer36j(t *testing.T) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "harness.json")
	cfg := config.Defaults(root)
	existing := runnableTestConnection("old")
	existing.Reasoning.Preserve = false
	existing.StoreActiveModel()
	cfg.Connections = []config.Connection{existing}
	cfg.Agents = []config.Agent{{Name: "agent_b", Toolset: config.FullToolset(), Thinking: false}, {Name: "Fixture", B: "old", Toolset: config.FullToolset(), Thinking: false}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	return newTestServer(t, &cfg, path, root, RuntimeRoots{Application: root, Data: root, Workspace: root}, events.NewBus()), path
}

func preserveOf(t *testing.T, server *Server, id string) bool {
	t.Helper()
	connection, ok := server.Connection(id)
	if !ok {
		t.Fatalf("no connection %s", id)
	}
	return connection.Reasoning.Preserve
}

// Item 36j (a): setup's "connect to a server" saves a new connection through the settings
// patch; it keeps reasoning between turns. One that arrives with its own models keeps theirs.
func TestANewConnectionFromSetupKeepsReasoning36j(t *testing.T) {
	server, _ := reasoningServer36j(t)
	if response := postConfigPatch(t, server, `{"connections":[{"id":"setup-model","label":"My model","base_url":"http://127.0.0.1:9","model":"served-model","context":{"n_ctx":8192}}]}`); response.Code != http.StatusOK {
		t.Fatalf("setup save: %d %s", response.Code, response.Body)
	}
	if connection, _ := server.Connection("setup-model"); !connection.Reasoning.Preserve || !connection.Reasoning.Enabled {
		t.Fatalf("new connection reasoning=%+v", connection.Reasoning)
	}
	if response := postConfigPatch(t, server, `{"connections":[{"id":"imported","label":"Imported","base_url":"http://127.0.0.1:9","model":"served-model","models":[{"model":"served-model","reasoning":{"control":"auto","enabled":true,"preserve":false},"context":{"n_ctx":8192}}]}]}`); response.Code != http.StatusOK {
		t.Fatalf("import: %d %s", response.Code, response.Body)
	}
	if preserveOf(t, server, "imported") {
		t.Fatal("an imported connection's own value is kept")
	}
	// an edit of the existing connection changes nothing it did not name
	if response := postConfigPatch(t, server, `{"connections":[{"id":"old","label":"renamed"}]}`); response.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", response.Code, response.Body)
	}
	if preserveOf(t, server, "old") {
		t.Fatal("the existing connection was changed")
	}
}

// Item 36j (a): Add model on a server already set up duplicates it for the new model.
func TestAModelAddedToAServerKeepsReasoning36j(t *testing.T) {
	server, _ := reasoningServer36j(t)
	response := httptest.NewRecorder()
	server.connection(response, httptest.NewRequest(http.MethodPost, "/api/connections/old/duplicate", strings.NewReader(`{"id":"setup-model","label":"Second","model":"second-model","context_size":8192}`)))
	if response.Code != http.StatusOK {
		t.Fatalf("duplicate: %d %s", response.Code, response.Body)
	}
	if !preserveOf(t, server, "setup-model") {
		t.Fatal("a new model added to a server keeps reasoning")
	}
	if preserveOf(t, server, "old") {
		t.Fatal("the source connection was changed")
	}
}

// Item 36j (a): a model installed on this computer becomes a connection that keeps reasoning.
func TestAnInstalledModelKeepsReasoning36j(t *testing.T) {
	server, _ := reasoningServer36j(t)
	if err := server.installedModelReady(context.Background(), modelinstall.State{ConnectionID: "installed-local", BaseURL: "http://127.0.0.1:9", Model: "local-model"}); err != nil {
		t.Fatal(err)
	}
	if connection, _ := server.Connection("installed-local"); !connection.Reasoning.Preserve || !connection.Reasoning.Enabled {
		t.Fatalf("installed reasoning=%+v", connection.Reasoning)
	}
}

// Item 36j (f): an agent made by setup, by import or from Settings thinks; an existing one
// that does not is left as it is.
func TestANewAgentHasNoThinkingSetting3au(t *testing.T) {
	server, _ := reasoningServer36j(t)
	if response := postConfigPatch(t, server, `{"agents":[{"name":"agent_b","toolset":["read_file"],"thinking":false},{"name":"Fixture","b":"old","toolset":["read_file"],"thinking":false},{"name":"Imported","toolset":["read_file"]}]}`); response.Code != http.StatusOK {
		t.Fatalf("import: %d %s", response.Code, response.Body)
	}
	// item 3bz: a legacy binding becomes the agent's default model; the legacy field is gone
	for _, agent := range server.cfg.Agents {
		if agent.ModelAssignment == nil || agent.B != "" {
			t.Fatalf("agent's binding is not its default: %+v", agent)
		}
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/agents", strings.NewReader(`{"action":"add","name":"Added"}`))
	request.Header.Set("Content-Type", "application/json")
	authorizeMutation(request, server)
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("add: %d %s", response.Code, response.Body)
	}
	if agent := server.cfg.Agents[len(server.cfg.Agents)-1]; agent.Name != "Added" || agent.ID == "" || agent.ModelAssignment == nil { // item 3bz: every agent has a default
		t.Fatalf("added: %+v", agent)
	}
}

// Item 36j (b): Recommended offers reasoning kept between turns where the server can reason
// and it is off; never where the server returns no reasoning or Eval decided it stays off.
// Whether an agent thinks is its own switch (item 2y0) and is not offered here.
func TestRecommendedOffersKeptReasoning36j(t *testing.T) {
	server, path := reasoningServer36j(t)
	before, _ := os.ReadFile(path)
	recommend := func() string {
		response := httptest.NewRecorder()
		server.connection(response, httptest.NewRequest(http.MethodPost, "/api/connections/old/recommended", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("recommended: %d %s", response.Code, response.Body)
		}
		return response.Body.String()
	}
	if body := recommend(); !strings.Contains(body, `"reasoning.preserve":true`) || !strings.Contains(body, `"reasoning.preserve":"shipped default"`) || strings.Contains(body, "reasoning.enabled") {
		t.Fatalf("offered: %s", body)
	}
	// Recommended writes nothing: accepting is his Save
	if after, _ := os.ReadFile(path); string(after) != string(before) || preserveOf(t, server, "old") {
		t.Fatal("Recommended changed the connection")
	}
	set := func(change func(*config.Connection)) {
		server.mu.Lock()
		change(&server.cfg.Connections[0])
		server.mu.Unlock()
	}
	set(func(c *config.Connection) { c.Capabilities.ReasoningEmission = "none" })
	if body := recommend(); strings.Contains(body, "reasoning.preserve") || strings.Contains(body, "reasoning.enabled") {
		t.Fatalf("offered for a server without reasoning: %s", body)
	}
	set(func(c *config.Connection) {
		c.Capabilities.ReasoningEmission = "structured"
		c.Measurement = &config.Measurement{Passed: 1, Total: 1, Decision: &config.ReasoningDecision{Enabled: false}}
	})
	if body := recommend(); strings.Contains(body, "reasoning.preserve") {
		t.Fatalf("offered against Eval's decision: %s", body)
	}
	// accepting is a Save of the offered value
	set(func(c *config.Connection) { c.Measurement = nil })
	if response := postConfigPatch(t, server, `{"connections":[{"id":"old","reasoning":{"preserve":true}}]}`); response.Code != http.StatusOK || !preserveOf(t, server, "old") {
		t.Fatalf("accept: %d %s", response.Code, response.Body)
	}
}
