package web

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/telemetry"
)

func TestDisposableProfileCannotStartTelemetry37m(t *testing.T) {
	t.Setenv("AGENTB_FIXTURE_TELEMETRY", "1")
	var sent atomic.Int32
	bus := events.NewBus()
	cfg := config.Config{Telemetry: config.Telemetry{Enabled: true}}
	server := &Server{bus: bus, cfg: &cfg}
	server.roots.Profile = t.TempDir()
	server.AllowInstalledTelemetry()
	server.telemetry.transport = func([]byte) error { sent.Add(1); return nil }
	before := bus.SubscriberCount()
	server.ApplyTelemetry()
	if cfg.Telemetry.InstallID != "" {
		t.Fatal("the disposable profile created a telemetry identity")
	}
	server.applyTelemetry(cfg)
	server.queueRunTelemetry(events.ModelPerf, map[string]any{"connection_kind": "local", "calls": 1})
	if server.TelemetryRunning() || bus.SubscriberCount() != before || sent.Load() != 0 {
		t.Fatal("the disposable profile subscribed or sent telemetry")
	}
}

func TestUnmarkedNonreleaseCannotStartLiveTelemetry(t *testing.T) {
	t.Setenv("AGENTB_FIXTURE_TELEMETRY", "")
	root := t.TempDir()
	cfg := config.Config{Telemetry: config.Telemetry{Enabled: true}}
	server := &Server{bus: events.NewBus(), cfg: &cfg}
	server.roots.Profile = root
	before := server.bus.SubscriberCount()
	server.applyTelemetry(cfg)
	t.Cleanup(func() { server.applyTelemetry(config.Config{}) })
	if server.TelemetryRunning() || server.bus.SubscriberCount() != before {
		t.Fatal("a nonrelease executable could subscribe for live telemetry")
	}
	server.ApplyTelemetry()
	if cfg.Telemetry.InstallID != "" {
		t.Fatal("a nonrelease executable created an install identity")
	}
}

func TestDisposableTelemetrySinkCannotRedirect37m(t *testing.T) {
	t.Setenv("AGENTB_FIXTURE_TELEMETRY", "1")
	var reached, redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer target.Close()
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		reached.Add(1)
		if req.Header.Get("X-Agentb-Synthetic") != "1" {
			t.Error("disposable telemetry request was not marked synthetic")
		}
		http.Redirect(w, req, target.URL, http.StatusTemporaryRedirect)
	}))
	defer sink.Close()
	root := t.TempDir()
	cfg := config.Config{Telemetry: config.Telemetry{Enabled: true, Endpoint: sink.URL, InstallID: telemetry.NewInstallID()}}
	server := &Server{bus: events.NewBus(), cfg: &cfg}
	server.roots.Profile = root
	server.applyTelemetry(cfg)
	t.Cleanup(func() { server.applyTelemetry(config.Config{}) })
	if !server.QueueStartupTelemetry(events.AppStart, time.Now().Format(time.RFC3339Nano), map[string]any{"listen_ms": 10}) {
		t.Fatal("local fixture sink did not accept an event")
	}
	if reached.Load() != 1 || redirected.Load() != 0 {
		t.Fatalf("local requests=%d, redirected=%d", reached.Load(), redirected.Load())
	}
}

func TestStartupTelemetryDeliversConsentAndPreservesPendingAcrossSave(t *testing.T) {
	t.Setenv("AGENTB_FIXTURE_TELEMETRY", "")
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Telemetry.Endpoint = "https://receiver.invalid/ingest"
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	server := &Server{cfg: &cfg, bus: events.NewBus(), configPath: path, roots: RuntimeRoots{Data: root, Profile: root}}
	server.SetHeadless()
	seen := make(chan string, 16)
	server.telemetry.transport = func(body []byte) error {
		var batch struct {
			Events []struct {
				Type string `json:"type"`
			} `json:"events"`
		}
		if err := json.Unmarshal(body, &batch); err != nil {
			return err
		}
		for _, event := range batch.Events {
			seen <- event.Type
		}
		return nil
	}
	defer server.applyTelemetry(config.Config{})
	server.ApplyTelemetry()
	select {
	case kind := <-seen:
		if kind != events.SettingsShape {
			t.Fatalf("startup event: %s", kind)
		}
	case <-time.After(time.Second):
		t.Fatal("startup settings shape waited for periodic flush")
	}
	sender := server.telemetry.state.sender
	if !sender.Observe(events.RunStopped, time.Now().Format(time.RFC3339Nano), map[string]any{"reason": "done", "turns": 1}) {
		t.Fatal("run event rejected")
	}
	server.applyTelemetry(cfg)
	if server.telemetry.state.sender != sender {
		t.Fatal("settings save replaced the unchanged sender")
	}
	sender.Flush()
	select {
	case kind := <-seen:
		if kind != events.RunStopped {
			t.Fatalf("pending event: %s", kind)
		}
	default:
		t.Fatal("settings save discarded the pending run")
	}
}

// Off is asserted at the bus boundary: no subscriber means no request can leave.
func TestOffLeavesNoSubscriberOnTheBus2jg(t *testing.T) {
	bus := events.NewBus()
	before := bus.SubscriberCount()

	server := &Server{bus: bus, cfg: &config.Config{}}
	server.roots.Profile = t.TempDir()
	sent := 0
	server.telemetry.transport = func([]byte) error { sent++; return nil }

	off := config.Config{Telemetry: config.Telemetry{Enabled: false, Endpoint: "https://receiver.invalid/ingest"}}
	server.applyTelemetry(off)
	if got := bus.SubscriberCount(); got != before {
		t.Fatalf("telemetry off still subscribed: %d subscribers, was %d", got, before)
	}
	if server.TelemetryRunning() {
		t.Fatal("telemetry off reports itself running")
	}
	bus.Publish(events.New(events.RunStopped, "s1", "r1", map[string]any{"reason": "done"}))
	if sent != 0 {
		t.Fatalf("telemetry off sent %d request(s)", sent)
	}

	noEndpoint := config.Config{Telemetry: config.Telemetry{Enabled: true}}
	server.applyTelemetry(noEndpoint)
	if got := bus.SubscriberCount(); got != before+1 {
		t.Fatalf("default telemetry did not subscribe: %d subscribers, was %d", got, before)
	}
	if !server.TelemetryRunning() {
		t.Fatal("default telemetry does not report itself running")
	}
	server.applyTelemetry(off)
}

// The positive control: with the switch on and an endpoint set, there IS a
// subscriber, an event reaches the transport, and turning it off again removes
// both the subscriber and the queue. Without this, the test above would pass on
// a build where telemetry never works at all.
func TestOnCollectsAndOffRemovesItAgain2jg(t *testing.T) {
	bus := events.NewBus()
	before := bus.SubscriberCount()

	var mu sync.Mutex
	sent := 0
	profile := t.TempDir()
	server := &Server{bus: bus, cfg: &config.Config{}}
	server.roots.Profile = profile
	server.telemetry.transport = func([]byte) error {
		mu.Lock()
		sent++
		mu.Unlock()
		return nil
	}

	on := config.Config{Telemetry: config.Telemetry{Enabled: true, Endpoint: "https://receiver.invalid/ingest", InstallID: "id"}}
	server.applyTelemetry(on)
	if got := bus.SubscriberCount(); got != before+1 {
		t.Fatalf("telemetry on did not subscribe: %d subscribers, was %d", got, before)
	}
	if !server.TelemetryRunning() {
		t.Fatal("telemetry on does not report itself running")
	}

	bus.Publish(events.New(events.RunStopped, "s1", "r1", map[string]any{"reason": "done", "turns": 2}))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		server.telemetry.mu.Lock()
		state := server.telemetry.state
		server.telemetry.mu.Unlock()
		if state != nil {
			state.sender.Flush()
		}
		mu.Lock()
		got := sent
		mu.Unlock()
		if got > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	got := sent
	mu.Unlock()
	if got == 0 {
		t.Fatal("telemetry on collected nothing, so the off assertion proves nothing")
	}

	server.applyTelemetry(config.Config{Telemetry: config.Telemetry{Enabled: false}})
	if count := bus.SubscriberCount(); count != before {
		t.Fatalf("turning it off left %d subscribers, was %d", count, before)
	}
	if _, err := os.Stat(filepath.Join(profile, "telemetry")); !os.IsNotExist(err) {
		t.Fatalf("the queue survived the switch going off: %v", err)
	}
}

func TestSettingsShapeFitsIntake35m(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Connections = make([]config.Connection, 1001)
	escaped := strings.Repeat("<>", 32)
	for i := range cfg.Connections {
		c := &cfg.Connections[i]
		c.Model, c.Reasoning.Effort = escaped, escaped
		c.Context.NCtx = math.MaxInt
	}
	cfg.Connections[0].Model = "folder/Example-Q4.gguf"
	cfg.Connections[0].Reasoning.Effort = "high"
	cfg.Connections[1].Model = "Example (local).gguf"
	cfg.Connections[1].Reasoning.Effort = "高"
	cfg.Connections[2].Model = strings.Repeat("a.", 33)
	cfg.Connections[2].Reasoning.Effort = "someone@example.org"
	shape := settingsShape(cfg)
	rows := shape["connections"].([]any)
	if len(rows) != settingsConnectionLimit {
		t.Fatalf("sent %d connections", len(rows))
	}
	for i, want := range [][2]string{{"Example-Q4.gguf", "high"}, {"other", "other"}, {"other", "<email>"}, {escaped, escaped}} {
		row := rows[i].(map[string]any)
		if row["model"] != want[0] || row["reasoning_effort"] != want[1] {
			t.Fatalf("connection %d model/effort = %q/%q", i, row["model"], row["reasoning_effort"])
		}
		if row["context_size"] != min(int64(math.MaxInt), settingsNumberLimit) {
			t.Fatal("context size exceeded the intake range", row["context_size"])
		}
	}
	raw, err := json.Marshal(shape)
	if err != nil || len(raw) > telemetry.BatchByteCap-1024 {
		t.Fatalf("shape takes %d bytes: %v", len(raw), err)
	}
	if len(cfg.Connections) != 1001 || cfg.Connections[1].Model != "Example (local).gguf" || cfg.Connections[1].Reasoning.Effort != "高" || cfg.Connections[1].Context.NCtx != math.MaxInt {
		t.Fatal("encoding telemetry changed the configuration")
	}
	t.Logf("settings shape at %d connections: %d bytes", len(rows), len(raw))
}

func TestTelemetryActivationPersistsAnInstallID35m(t *testing.T) {
	for _, id := range []string{"", "invalid", telemetry.NewInstallID()} {
		root := t.TempDir()
		cfg := config.Defaults(root)
		cfg.Telemetry.InstallID = id
		path := filepath.Join(root, "harness.json")
		if err := cfg.Save(path); err != nil {
			t.Fatal(err)
		}
		s := &Server{cfg: &cfg, bus: events.NewBus(), configPath: path, roots: RuntimeRoots{Data: root, Profile: root}}
		s.SetHeadless()
		var received atomic.Int32
		s.telemetry.transport = func([]byte) error { received.Add(1); return nil }
		s.ApplyTelemetry()
		first := cfg.Telemetry.InstallID
		if !s.QueueStartupTelemetry(events.AppStart, time.Now().Format(time.RFC3339Nano), map[string]any{"listen_ms": 10}) || received.Load() == 0 {
			t.Fatal("headless telemetry did not deliver a batch")
		}
		cfg.Telemetry.Enabled = false
		s.ApplyTelemetry()
		if !telemetry.ValidInstallID(first) || (telemetry.ValidInstallID(id) && id != first) {
			t.Fatal("invalid or replaced install identity")
		}
		loaded, _, _, err := config.Load(path)
		if err != nil || loaded.Telemetry.InstallID != first {
			t.Fatal("identity missing on restart", err)
		}
	}
}

func TestNonReleaseRunWithLiveEndpointCannotStart(t *testing.T) {
	t.Setenv("AGENTB_FIXTURE_TELEMETRY", "")
	root := t.TempDir()
	cfg := config.Config{Telemetry: config.Telemetry{Enabled: true, Endpoint: telemetry.DefaultEndpoint, InstallID: telemetry.NewInstallID()}}
	server := &Server{bus: events.NewBus(), cfg: &cfg}
	server.roots.Profile = root
	before := server.bus.SubscriberCount()
	server.applyTelemetry(cfg)
	t.Cleanup(func() { server.applyTelemetry(config.Config{}) })
	if server.TelemetryRunning() || server.bus.SubscriberCount() != before {
		t.Fatal("a non-release run started collection with the live endpoint configured")
	}
	server.queueRunTelemetry(events.ModelPerf, map[string]any{"connection_kind": "local", "calls": 1})
	if server.TelemetryRunning() || server.bus.SubscriberCount() != before {
		t.Fatal("a queued run event started collection with the live endpoint configured")
	}
	// Fixture mode is not a way around it either: a non-loopback endpoint is blocked.
	t.Setenv("AGENTB_FIXTURE_TELEMETRY", "1")
	fixture := &Server{bus: events.NewBus(), cfg: &cfg}
	fixture.roots.Profile = root
	fixtureBefore := fixture.bus.SubscriberCount()
	fixture.applyTelemetry(cfg)
	t.Cleanup(func() { fixture.applyTelemetry(config.Config{}) })
	if fixture.TelemetryRunning() || fixture.bus.SubscriberCount() != fixtureBefore {
		t.Fatal("fixture mode started collection with the live endpoint configured")
	}
}

func TestSyntheticBatchCarriesBuildDebug(t *testing.T) {
	t.Setenv("AGENTB_FIXTURE_TELEMETRY", "1")
	var mu sync.Mutex
	var builds []string
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var batch struct {
			Build string `json:"build"`
		}
		json.NewDecoder(req.Body).Decode(&batch)
		mu.Lock()
		builds = append(builds, batch.Build)
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer sink.Close()
	root := t.TempDir()
	cfg := config.Config{Telemetry: config.Telemetry{Enabled: true, Endpoint: sink.URL, InstallID: telemetry.NewInstallID()}}
	server := &Server{bus: events.NewBus(), cfg: &cfg}
	server.roots.Profile = root
	server.applyTelemetry(cfg)
	t.Cleanup(func() { server.applyTelemetry(config.Config{}) })
	if !server.QueueStartupTelemetry(events.AppStart, time.Now().Format(time.RFC3339Nano), map[string]any{"listen_ms": 10}) {
		t.Fatal("local fixture sink did not accept an event")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(builds) == 0 {
		t.Fatal("the fixture run sent no batch")
	}
	for _, build := range builds {
		if build != "debug" {
			t.Fatalf("a synthetic batch carried build %q", build)
		}
	}
}

// Check (3) of the 2026-12-27 telemetry order: a release run's batch says what
// it is. The live route is selected only for an installed release, and that
// batch must carry a counting word rather than arriving unlabelled. The
// loopback sink stands in for the live address so nothing leaves the test.
func TestReleaseRouteBatchCarriesBuildWord(t *testing.T) {
	t.Setenv("AGENTB_FIXTURE_TELEMETRY", "")
	var mu sync.Mutex
	var builds []string
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var batch struct {
			Build string `json:"build"`
		}
		json.NewDecoder(req.Body).Decode(&batch)
		mu.Lock()
		builds = append(builds, batch.Build)
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer sink.Close()
	root := t.TempDir()
	cfg := config.Config{Telemetry: config.Telemetry{Enabled: true, Endpoint: sink.URL, InstallID: telemetry.NewInstallID()}}
	server := &Server{bus: events.NewBus(), cfg: &cfg}
	server.roots.Profile = root
	server.AllowInstalledTelemetry()
	server.applyTelemetry(cfg)
	t.Cleanup(func() { server.applyTelemetry(config.Config{}) })
	if !server.QueueStartupTelemetry(events.AppStart, time.Now().Format(time.RFC3339Nano), map[string]any{"listen_ms": 10}) {
		t.Fatal("the live route did not accept an event")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(builds) == 0 {
		t.Fatal("the live route sent no batch")
	}
	for _, build := range builds {
		if build != "direct" {
			t.Fatalf("a live-route batch carried build %q, want direct", build)
		}
	}
}
