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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

// slotServer stands in for a model server with a behaviour toward overlap:
// "refuse" answers an overlapping request 503 "no slot available", "accept"
// serves two at once, "quota" refuses with 429. "hold" keeps the first request
// open until released.
type slotServer struct {
	server   *httptest.Server
	inFlight atomic.Int32
	peak     atomic.Int32
	requests atomic.Int32
	refused  atomic.Int32
	release  chan struct{}
	once     sync.Once
}

func newSlotServer(t *testing.T, behaviour string, hold bool) *slotServer {
	t.Helper()
	slots := &slotServer{release: make(chan struct{})}
	slots.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		if r.Method != http.MethodPost {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "fake"}}})
			return
		}
		if !strings.Contains(r.URL.Path, "chat/completions") {
			_ = json.NewEncoder(w).Encode(map[string]any{})
			return
		}
		number := slots.requests.Add(1)
		now := slots.inFlight.Add(1)
		defer slots.inFlight.Add(-1)
		for peak := slots.peak.Load(); now > peak && !slots.peak.CompareAndSwap(peak, now); peak = slots.peak.Load() {
		}
		switch {
		case behaviour == "quota":
			slots.refused.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"type":"insufficient_quota","message":"quota exceeded"}}`))
			return
		case behaviour == "refuse" && now > 1:
			slots.refused.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":503,"message":"no slot available"}}`))
			return
		}
		if hold && number == 1 {
			<-slots.release
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"answered\"},\"finish_reason\":null}]}\n\n" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n"))
	}))
	t.Cleanup(func() { slots.free(); slots.server.Close() })
	return slots
}

func (s *slotServer) free() { s.once.Do(func() { close(s.release) }) }

type capacityRig struct {
	registry  *session.Registry
	scheduler *agent.Scheduler
	bus       *events.Bus
	root      string
}

func newCapacityRig(t *testing.T, connections ...config.Connection) capacityRig {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Connections = connections
	cfg.Agents = []config.Agent{{Name: "agent_b", Prompt: "p", Toolset: []string{"read_file"}}}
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
	return capacityRig{registry: registry, scheduler: scheduler, bus: bus, root: root}
}

func slotConnection(id, url string, slots int) config.Connection {
	connection := runnableTestConnection(id)
	connection.Label, connection.BaseURL, connection.Model, connection.RequestTimeoutS, connection.MaxConcurrent = id, url, "fake", 30, slots
	connection.Capabilities.Streaming = false // the stand-in answers whole responses
	return connection
}

func (rig capacityRig) chat(t *testing.T, label, connectionID string) *session.Session {
	t.Helper()
	item, err := rig.registry.Create(label, "agent_b", rig.root)
	if err != nil {
		t.Fatal(err)
	}
	if connectionID != "" {
		if err := rig.registry.RebindConnection(item.ID, connectionID); err != nil {
			t.Fatal(err)
		}
	}
	return item
}

func lastStop(t *testing.T, events <-chan events.Event, sessionID string, within time.Duration) map[string]any {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case event := <-events:
			if event.SessionID == sessionID && event.Type == "run.stopped" {
				data, _ := event.Data.(map[string]any)
				return data
			}
		case <-deadline:
			t.Fatalf("no run.stopped for %s", sessionID)
		}
	}
}

// Item 345 check 3: with two slots allowed, a server that explicitly refuses
// overlap keeps the second turn waiting behind the first (it says so and is
// sent again once the first ends); a server that accepts two serves both at
// once; a quota refusal is shown as quota; an unrelated connection stays usable;
// and Stop ends a waiting turn at once.
func TestOverlappingRunsMeetTheServersCapacity345(t *testing.T) {
	t.Run("refuses overlap", func(t *testing.T) {
		busy, other := newSlotServer(t, "refuse", true), newSlotServer(t, "accept", false)
		rig := newCapacityRig(t, slotConnection("busy", busy.server.URL, 2), slotConnection("other", other.server.URL, 1))
		stream, unsubscribe := rig.bus.Subscribe()
		defer unsubscribe()
		first, second, unrelated := rig.chat(t, "first", "busy"), rig.chat(t, "second", "busy"), rig.chat(t, "unrelated", "other")
		if _, err := rig.scheduler.Submit(context.Background(), first.ID, "first turn"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return busy.inFlight.Load() == 1 }, "the first turn did not reach the server")
		if _, err := rig.scheduler.Submit(context.Background(), second.ID, "second turn"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return busy.refused.Load() >= 1 }, "the server did not refuse the overlapping request")
		// the unrelated connection answers while the busy one is held
		if _, err := rig.scheduler.Submit(context.Background(), unrelated.ID, "elsewhere"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return !rig.scheduler.Active(unrelated.ID) }, "an unrelated connection was held up")
		time.Sleep(300 * time.Millisecond)
		if busy.refused.Load() != 1 {
			t.Fatalf("the waiting turn kept knocking: %d refusals", busy.refused.Load())
		}
		busy.free()
		waitFor(t, func() bool { return !rig.scheduler.Active(first.ID) && !rig.scheduler.Active(second.ID) }, "the two turns did not finish")
		stops := map[string]string{}
		for len(stops) < 2 {
			select {
			case event := <-stream:
				if event.Type == "run.stopped" && (event.SessionID == first.ID || event.SessionID == second.ID) {
					data, _ := event.Data.(map[string]any)
					stops[event.SessionID], _ = data["reason"].(string)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("stops=%v", stops)
			}
		}
		if stops[first.ID] != "done" || stops[second.ID] != "done" {
			t.Fatalf("stops=%v", stops)
		}
		if busy.requests.Load() != 3 {
			t.Fatalf("requests=%d, want first, refused, and the one retry", busy.requests.Load())
		}
	})
	t.Run("accepts two", func(t *testing.T) {
		both := newSlotServer(t, "accept", true)
		rig := newCapacityRig(t, slotConnection("both", both.server.URL, 2))
		first, second := rig.chat(t, "first", ""), rig.chat(t, "second", "")
		for _, item := range []*session.Session{first, second} {
			if _, err := rig.scheduler.Submit(context.Background(), item.ID, "turn"); err != nil {
				t.Fatal(err)
			}
		}
		waitFor(t, func() bool { return both.peak.Load() == 2 }, "two slots did not serve two turns at once")
		both.free()
		waitFor(t, func() bool { return !rig.scheduler.Active(first.ID) && !rig.scheduler.Active(second.ID) }, "the turns did not finish")
	})
	t.Run("quota", func(t *testing.T) {
		quota := newSlotServer(t, "quota", false)
		rig := newCapacityRig(t, slotConnection("quota", quota.server.URL, 1))
		stream, unsubscribe := rig.bus.Subscribe()
		defer unsubscribe()
		item := rig.chat(t, "q", "")
		if _, err := rig.scheduler.Submit(context.Background(), item.ID, "turn"); err != nil {
			t.Fatal(err)
		}
		data := lastStop(t, stream, item.ID, 30*time.Second)
		if detail, _ := data["detail"].(string); data["reason"] != "model_error" || !strings.HasPrefix(detail, "The model provider refused the request: quota or rate limit.") {
			t.Fatalf("stop=%v", data)
		}
	})
	t.Run("stop while waiting", func(t *testing.T) {
		busy := newSlotServer(t, "refuse", true)
		rig := newCapacityRig(t, slotConnection("busy", busy.server.URL, 2))
		first, second := rig.chat(t, "first", ""), rig.chat(t, "second", "")
		if _, err := rig.scheduler.Submit(context.Background(), first.ID, "first"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return busy.inFlight.Load() == 1 }, "first not in flight")
		if _, err := rig.scheduler.Submit(context.Background(), second.ID, "second"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return busy.refused.Load() == 1 }, "second not refused")
		stopped := time.Now()
		rig.scheduler.Stop(second.ID, false)
		waitFor(t, func() bool { return !rig.scheduler.Active(second.ID) }, "Stop did not end the waiting turn")
		if took := time.Since(stopped); took > 3*time.Second {
			t.Fatalf("Stop took %s", took)
		}
		if !rig.scheduler.Active(first.ID) {
			t.Fatal("stopping the waiting turn ended its neighbour")
		}
		busy.free()
	})
}
