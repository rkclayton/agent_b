package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

// rel-1.73.89 check 4: Recommended offers "reads images" from what Test saved, with
// no local model score behind it. It used to need a measurement first.
func TestRecommendedOffersReadsImagesAfterTestAlone(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	connection := runnableTestConnection("measured-by-test")
	connection.Capabilities.Vision = config.VisionReadsImages
	connection.Measurement = nil
	cfg.Connections = []config.Connection{connection}
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Application: root, Data: root, Workspace: root}, events.NewBus())
	recorder := httptest.NewRecorder()
	server.recommendConnection(recorder, httptest.NewRequest(http.MethodGet, "/", nil), "measured-by-test")
	var answer struct {
		Values  map[string]any `json:"values"`
		Sources map[string]string `json:"sources"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Values["reads_images"] != true || answer.Sources["reads_images"] != "Test" {
		t.Fatalf("Recommended after Test alone: values=%v sources=%v", answer.Values, answer.Sources)
	}
}

// capabilityStandIn lists the model and answers a tool call when tools are sent; it
// counts every request it receives. Everything else it answers with 503 so no check
// can conclude from noise.
func capabilityStandIn(t *testing.T, answerTools bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"fake"}]}`)
			return
		}
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Tools []any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.HasSuffix(r.URL.Path, "/images/generations") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		if answerTools && len(body.Tools) != 0 {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"main.go\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, `{"error":{"message":"model is loading"}}`)
	}))
	t.Cleanup(model.Close)
	return model, &requests
}

func capabilityServer(t *testing.T, baseURL string, connection config.Connection) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Agents = []config.Agent{{Name: "agent_b", Toolset: config.FullToolset()}}
	connection.BaseURL, connection.Model, connection.RequestTimeoutS = baseURL, "fake", 5
	connection.ID = "probed"
	cfg.Connections = []config.Connection{connection}
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Application: root, Data: root, Workspace: root}, events.NewBus())
	return server, path
}

// the connection as capabilityServer stored it, for passing to testCapabilities.
func probedConnection(model string) config.Connection {
	connection := runnableTestConnection("probed")
	connection.Model = model
	return connection
}

// rel-1.73.89 check 3: a measured runs at once and a saved size limit survive the
// update and a Test that reached no conclusion about either.
func TestSavedRunsAtOnceAndSizeLimitSurviveUpdateAndTest(t *testing.T) {
	model, _ := capabilityStandIn(t, false)
	connection := probedConnection("fake")
	connection.BaseURL = model.URL
	connection.Capabilities = config.Capabilities{ToolCalls: true, ObservedByteLimit: 400000, Findings: []string{"size limit: 400000 bytes observed 2026-12-31"}}
	connection.Measurement = &config.Measurement{RunsAtOnce: 4, ContextWindow: 32768, Passed: 10, Total: 10}
	server, path := capabilityServer(t, model.URL, connection)
	server.testCapabilities(context.Background(), "probed", connection)
	reloaded, _, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	kept := reloaded.Connections[0]
	if kept.Measurement == nil || kept.Measurement.RunsAtOnce != 4 {
		t.Fatalf("the measured runs at once did not survive: %+v", kept.Measurement)
	}
	found := false
	for _, finding := range kept.Capabilities.Findings {
		if strings.HasPrefix(finding, "size limit:") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the saved size limit did not survive: %v", kept.Capabilities.Findings)
	}
}

// rel-1.73.89 check 5: Test on a stand-in with tools and images saves both.
func TestTestSavesToolsAndImages(t *testing.T) {
	model, _ := capabilityStandIn(t, true)
	connection := probedConnection("fake")
	connection.BaseURL = model.URL
	server, _ := capabilityServer(t, model.URL, connection)
	line := server.testCapabilities(context.Background(), "probed", connection)
	saved, ok := server.Connection("probed")
	if !ok {
		t.Fatal("the connection is gone")
	}
	if !saved.Capabilities.ToolCalls || !saved.Capabilities.Images {
		t.Fatalf("tools or images were not saved: %+v", saved.Capabilities)
	}
	if !strings.Contains(line, "call tools") {
		t.Fatalf("the result line does not say what the model can do: %q", line)
	}
}

// rel-1.73.89 check 5: a server that reaches no conclusion keeps what was saved.
func TestTestKeepsSavedValuesWhenTheServerAnswersNothing(t *testing.T) {
	model, _ := capabilityStandIn(t, false)
	connection := probedConnection("fake")
	connection.BaseURL = model.URL
	connection.Capabilities = config.Capabilities{ToolCalls: true, Vision: config.VisionReadsImages, Images: true}
	server, _ := capabilityServer(t, model.URL, connection)
	line := server.testCapabilities(context.Background(), "probed", connection)
	now, ok := server.Connection("probed")
	if !ok {
		t.Fatal("the connection is gone")
	}
	if !now.Capabilities.ToolCalls || now.Capabilities.Vision != config.VisionReadsImages || !now.Capabilities.Images {
		t.Fatalf("a check with no answer changed what was saved: %+v", now.Capabilities)
	}
	if !strings.Contains(strings.Join(now.Capabilities.Findings, "\n"), "kept") {
		t.Fatalf("the findings do not say the stored values were kept: %v", now.Capabilities.Findings)
	}
	if line == "" {
		t.Fatal("the result line is empty")
	}
}

// rel-1.73.89 check 5 and the operator's question (2026-12-31 22:20): while a chat
// is answering on this server, Test sends nothing more — one request was already
// its reply — and says so.
func TestTestSendsNothingMoreWhileAChatIsRunning(t *testing.T) {
	model, requests := capabilityStandIn(t, true)
	connection := probedConnection("fake")
	connection.BaseURL = model.URL
	connection.Capabilities = config.Capabilities{}
	server, _ := capabilityServer(t, model.URL, connection)
	root := t.TempDir()
	bus := events.NewBus()
	writers, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writers.Close() })
	bus.SetSink(writers.Write)
	registry := session.NewRegistry(bus, writers, server.Connection, 0, server.ConfigSnapshot)
	server.SetRegistry(registry)
	chat, err := registry.Create("running chat", "agent_b", root)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.SetConnection(chat.ID, "probed"); err != nil {
		t.Fatal(err)
	}
	run := chat.Snapshot().Run
	run.Status = "running"
	chat.SetRun(run)
	before := requests.Load()
	line := server.testCapabilities(context.Background(), "probed", connection)
	if requests.Load() != before {
		t.Fatalf("Test sent %d more requests while a chat was running", requests.Load()-before)
	}
	if line != "Not checked for tools and pictures while a chat is running" {
		t.Fatalf("the result line does not say why: %q", line)
	}
	now, _ := server.Connection("probed")
	if now.Capabilities.ProbedAt != "" || len(now.Capabilities.Findings) != 0 {
		t.Fatalf("a capability was saved although nothing was checked: %+v", now.Capabilities)
	}
}