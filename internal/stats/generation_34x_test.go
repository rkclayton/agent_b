package stats

import (
	"path/filepath"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

// Item 34x check 4: generating time is summed only where a response recorded
// it, with its completion tokens, and a run counts once if any answer had it.
func TestLedgerCountsGenerationTimeOnlyWhereRecorded34x(t *testing.T) {
	root := t.TempDir()
	bus := events.NewBus()
	writers, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	cfg := config.Defaults(root)
	connection := cfg.Connections[0]
	connection.BaseURL, connection.Model = "http://127.0.0.1:1", "model"
	cfg.Connections[0] = connection
	registry := session.NewRegistry(bus, writers, func(string) (*config.Connection, bool) { return &connection, true }, 40, func() config.Config { return cfg })
	manager := New(root, registry, bus)
	item, err := registry.Create("main", cfg.DefaultAgentID(), root)
	if err != nil {
		t.Fatal(err)
	}
	response := func(run string, data map[string]any) {
		bus.Publish(events.New(events.ModelRequest, item.ID, run, map[string]any{"turn": 1}))
		bus.Publish(events.New(events.ModelResponse, item.ID, run, data))
	}
	bus.Publish(events.New(events.RunStarted, item.ID, "r1", map[string]any{"run_id": "r1"}))
	response("r1", map[string]any{"content": "", "duration_ms": 9000, "generation_ms": 2000, "generation_source": "measured", "usage": map[string]any{"completion_tokens": 80}})
	response("r1", map[string]any{"content": "done", "duration_ms": 3000, "generation_ms": 500, "generation_source": "server", "usage": map[string]any{"completion_tokens": 20}})
	bus.Publish(events.New(events.RunStopped, item.ID, "r1", map[string]any{"reason": "done"}))
	// a run from a build that did not record generating time, and an answer
	// whose server reported no tokens: neither is in the figure
	bus.Publish(events.New(events.RunStarted, item.ID, "r2", map[string]any{"run_id": "r2"}))
	response("r2", map[string]any{"content": "done", "duration_ms": 4000, "usage": map[string]any{"completion_tokens": 50}})
	response("r2", map[string]any{"content": "done", "duration_ms": 4000, "generation_ms": 900, "usage": map[string]any{"completion_tokens": 0}})
	bus.Publish(events.New(events.RunStopped, item.ID, "r2", map[string]any{"reason": "done"}))
	deadline := time.Now().Add(2 * time.Second)
	var ledger Ledger
	for time.Now().Before(deadline) {
		if ledger = manager.Snapshot(cfg.Agents[0].OwnerID); ledger.Agent.Runs == 2 && ledger.Agent.Reliability.Completed == 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	got := ledger.Agent
	if got.GenerationMS != 2500 || got.GenerationTokens != 100 || got.GenerationRuns != 1 {
		t.Fatalf("generation ms=%d tokens=%d runs=%d", got.GenerationMS, got.GenerationTokens, got.GenerationRuns)
	}
	if c := ledger.Connections[connection.ID]; c.GenerationRuns != 1 || c.GenerationMS != 2500 {
		t.Fatalf("connection row=%+v", c)
	}
}
