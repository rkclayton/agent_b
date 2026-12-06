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

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

// holdingEndpoint answers like countingEndpoint but can hold its answers until
// released, so a run stays in flight while the test acts.
type holdingEndpoint struct {
	server *httptest.Server
	hits   atomic.Int32
	bodies chan string
	hold   atomic.Bool
	free   chan struct{}
}

func newHoldingEndpoint(t *testing.T, name string) *holdingEndpoint {
	t.Helper()
	endpoint := &holdingEndpoint{bodies: make(chan string, 32), free: make(chan struct{})}
	endpoint.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "fake"}}})
			return
		}
		endpoint.hits.Add(1)
		select {
		case endpoint.bodies <- string(data):
		default:
		}
		if endpoint.hold.Load() {
			<-endpoint.free
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "from " + name}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 1, "completion_tokens": 1},
		})
	}))
	t.Cleanup(endpoint.server.Close)
	t.Cleanup(endpoint.server.CloseClientConnections)
	return endpoint
}

// Item 345 checks 1 and 2: "Model for this chat" keeps the chat's agent and
// routes only that chat; two chats of one agent run at once, each on its own
// endpoint; a default change leaves a chosen model alone; a choice made during a
// run waits for the next run while the turn in flight stays on its model; and
// "Agent default" restores the agent's model.
func TestModelForThisChatRoutesOnlyThatChat345(t *testing.T) {
	alpha, beta := newHoldingEndpoint(t, "alpha"), newHoldingEndpoint(t, "beta")
	root := t.TempDir()
	cfg := config.Defaults(root)
	first := runnableTestConnection("alpha")
	first.Label, first.BaseURL, first.Model, first.RequestTimeoutS = "Alpha", alpha.server.URL, "fake", 5
	second := runnableTestConnection("beta")
	second.Label, second.BaseURL, second.Model, second.RequestTimeoutS = "Beta", beta.server.URL, "fake", 5
	cfg.Connections = []config.Connection{first, second}
	cfg.Agents = []config.Agent{{Name: "agent_b", Prompt: "the agent's own prompt", Toolset: []string{"read_file"}}}
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	bus := events.NewBus()
	writers, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writers.Close() })
	bus.SetSink(writers.Write)
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Application: root, Data: root, Workspace: root}, bus)
	registry := session.NewRegistry(bus, writers, server.Connection, 0, server.ConfigSnapshot)
	server.SetRegistry(registry)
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

	chosen, err := registry.Create("chosen", "agent_b", root)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := registry.Create("plain", "agent_b", root)
	if err != nil {
		t.Fatal(err)
	}
	choose := func(id, model string) int {
		request := httptest.NewRequest(http.MethodPost, "/api/sessions/"+id, strings.NewReader(`{"model":"`+model+`"}`))
		authorizeMutation(request, server)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response.Code
	}
	if code := choose(chosen.ID, "beta"); code != http.StatusOK {
		t.Fatalf("choosing a model answered %d", code)
	}
	if got := chosen.Snapshot(); got.ConnectionID != "beta" || got.AgentID != "agent_b" || !got.ModelOverride || got.PromptAddendum != "the agent's own prompt" {
		t.Fatalf("chosen chat=%+v", got)
	}
	if got := plain.Snapshot(); got.ConnectionID != "alpha" || got.ModelOverride {
		t.Fatalf("the other chat changed: %+v", got)
	}

	// two chats of the same agent at once, each on its own endpoint
	if _, err := scheduler.Submit(context.Background(), chosen.ID, "question for beta"); err != nil {
		t.Fatal(err)
	}
	if _, err := scheduler.Submit(context.Background(), plain.ID, "question for alpha"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !scheduler.Active(chosen.ID) && !scheduler.Active(plain.ID) }, "the two runs did not finish")
	seen := func(endpoint *holdingEndpoint, want, not string) {
		t.Helper()
		for len(endpoint.bodies) > 0 {
			body := <-endpoint.bodies
			if strings.Contains(body, not) {
				t.Fatalf("an endpoint received the other chat's turn: %.200s", body)
			}
			if strings.Contains(body, want) {
				return
			}
		}
		t.Fatalf("the endpoint never received %q", want)
	}
	seen(beta, "question for beta", "question for alpha")
	seen(alpha, "question for alpha", "question for beta")

	// the agent's default is applied again: the chosen chat keeps its model
	if err := registry.ApplyAgentBinding("agent_b"); err != nil {
		t.Fatal(err)
	}
	if got := chosen.Snapshot(); got.ConnectionID != "beta" || !got.ModelOverride {
		t.Fatalf("a default change moved a chosen model: %+v", got)
	}

	// a choice during a run: the turn in flight stays on alpha, the next run uses beta
	alpha.hold.Store(true)
	if _, err := scheduler.Submit(context.Background(), plain.ID, "long turn"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return alpha.hits.Load() >= 2 }, "the long turn did not reach alpha")
	if code := choose(plain.ID, "beta"); code != http.StatusAccepted {
		t.Fatalf("a choice during a run answered %d", code)
	}
	if got := plain.Snapshot(); got.PendingModel != "beta" || got.ConnectionID != "alpha" {
		t.Fatalf("pending=%q connection=%q", got.PendingModel, got.ConnectionID)
	}
	betaBefore := beta.hits.Load()
	alpha.hold.Store(false)
	close(alpha.free)
	waitFor(t, func() bool { return !scheduler.Active(plain.ID) }, "the long turn did not finish")
	waitFor(t, func() bool { got := plain.Snapshot(); return got.ConnectionID == "beta" && got.PendingModel == "" }, "the pending choice was not applied after the run")
	if beta.hits.Load() != betaBefore {
		t.Fatal("the turn in flight moved to the new model")
	}
	if _, err := scheduler.Submit(context.Background(), plain.ID, "next turn"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !scheduler.Active(plain.ID) && beta.hits.Load() > betaBefore }, "the next run did not use the chosen model")

	// back to the agent's default
	if code := choose(plain.ID, "agent-default"); code != http.StatusOK {
		t.Fatalf("restoring the default answered %d", code)
	}
	if got := plain.Snapshot(); got.ConnectionID != "alpha" || got.ModelOverride {
		t.Fatalf("restored=%+v", got)
	}
	// an unknown model is refused with its reason
	if code := choose(plain.ID, "gone"); code != http.StatusBadRequest {
		t.Fatalf("an unknown model answered %d", code)
	}
}
