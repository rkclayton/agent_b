package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/tools"
)

// Item 2es: after a restart with a retained chat present, the chat `+` creates
// is a new id with its own scratch folder, and its first request carries the
// system prompt and the one user message: no retained history, no `files`.
// Ids minted after the restart do not repeat the retained chat's ids.
func TestNewChatAfterRestartCarriesNothingFromARetainedChat(t *testing.T) {
	root := t.TempDir()
	logs := filepath.Join(root, "logs")
	cfg := config.Defaults(filepath.Join(root, "scratch"))
	cfg.Context.Accounting = "estimated"
	connection := &cfg.Connections[0]
	connection.BaseURL = "http://127.0.0.1:1"
	connection.RequestTimeoutS = 1
	connection.Context.NCtx = 32768
	connection.Context.ReserveOutput = 8192
	connection.Capabilities.Tokenize = false
	connection.Capabilities.Streaming = true
	connection.Capabilities.ToolCalls = true
	connection.Capabilities.OverflowBehavior = "error"
	connections := func(id string) (*config.Connection, bool) { return connection, id == connection.ID }

	firstWriters, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	firstBus := events.NewBus()
	firstBus.SetDurableSink(firstWriters.WriteRecord, nil, nil)
	firstRegistry := session.NewRegistry(firstBus, firstWriters, connections, 40, func() config.Config { return cfg })
	firstRegistry.SetProfileRoot(root)
	retained, err := firstRegistry.Create("", cfg.DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	// Legacy tool records carry the task list in the transcript without
	// relying on a live tool instance or the model's retained message window.
	firstBus.Publish(events.New(events.ToolCallEvent, retained.ID, "r3", map[string]any{
		"name": "todo", "call_id": "task-write", "args": map[string]any{
			"items": []any{map[string]any{"text": "review the runbook", "status": "doing"}},
		},
	}))
	firstBus.Publish(events.New(events.ToolResult, retained.ID, "r3", map[string]any{
		"name": "todo", "call_id": "task-write", "ok": true, "preview": "task list updated",
	}))
	firstBus.Publish(events.New(events.ToolResult, retained.ID, "r3", map[string]any{
		"name": "fetch_url", "call_id": "external-read", "ok": true, "untrusted": true,
	}))
	for _, message := range []events.Message{
		{ID: "m-7", Role: "user", Category: "history", Content: "work on the runbook"},
		{ID: "m-8", Role: "tool", Category: "files", Content: "[byte window: offset=1 bytes=12 total=12 more=false]\n1: runbook text", Tokens: 900},
		{ID: "m-9", Role: "assistant", Category: "history", Content: "the runbook is saved"},
	} {
		retained.Append(message)
		firstBus.Publish(events.New(events.MessageAppended, retained.ID, "r3", map[string]any{"message": message}))
	}
	if err := firstWriters.Close(); err != nil {
		t.Fatal(err)
	}

	secondWriters, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secondWriters.Close() })
	secondBus := events.NewBus()
	var requests []events.Event
	var budgets []events.Event
	secondBus.SetDurableSink(func(record events.Event) (events.LogCursor, error) {
		switch record.Type {
		case events.ModelRequest:
			requests = append(requests, record)
		case events.BudgetEvent:
			budgets = append(budgets, record)
		}
		return secondWriters.WriteRecord(record)
	}, nil, nil)
	secondRegistry := session.NewRegistry(secondBus, secondWriters, connections, 40, func() config.Config { return cfg })
	secondRegistry.SetProfileRoot(root)
	restored, restoredFloor, err := restoreRetainedChats(secondWriters, secondRegistry, secondBus, 0)
	if err != nil || len(restored) != 1 || len(restored[0].Snapshot().Messages) != 3 {
		t.Fatalf("restore: %d chats, err %v", len(restored), err)
	}
	// The restored chat's new log generation projects its retained transcript,
	// not an empty chat (the gate caught the first attempt at this failing).
	projected, _, err := projection.ProjectFile(restored[0].LogPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	kept := false
	for _, entry := range projected.Chat {
		if entry.Type == "user" && entry.Text == "work on the runbook" {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("restored chat projects without its transcript: %+v", projected.Chat)
	}
	// Item 2m5: the floor comes back from the restore itself now, taken over the
	// projections it already holds, instead of from a second pass over the journals.
	if restoredFloor < 9 {
		t.Fatalf("id floor %d does not cover m-9", restoredFloor)
	}

	fresh, err := secondRegistry.CreateLike(restored[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ID == restored[0].ID || len(fresh.Snapshot().Messages) != 0 || fresh.Workspace == restored[0].Workspace {
		t.Fatalf("new chat id=%s messages=%d workspace=%s (retained %s at %s)", fresh.ID, len(fresh.Snapshot().Messages), fresh.Workspace, restored[0].ID, restored[0].Workspace)
	}
	taskTools := tools.New(tools.NewTodo())
	for chat, want := range map[*session.Session]string{restored[0]: `[{"text":"review the runbook","status":"doing"}]`, fresh: "[]"} {
		chat.ToolsEnabled["todo"] = true
		got := taskTools.CallDetailed(t.Context(), chat, "todo", map[string]any{"action": "read"})
		if !got.OK || got.Content != want {
			t.Fatalf("chat %q task list: %+v, want %s", chat.ID, got, want)
		}
	}
	if !restored[0].ExternalContentSeen() || fresh.ExternalContentSeen() {
		t.Fatal("external provenance was lost after restart or shared with a fresh chat")
	}

	template := filepath.Join(root, "system.md")
	if err := os.WriteFile(template, []byte("system\nmemory={{memory}}\ntools={{tools}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	renderer, err := agent.LoadTemplate(template)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(secondBus, tools.New(), renderer, connections, func() config.Config { return cfg })
	runner.ReserveIDs(restoredFloor)
	fresh.Runnable = true
	fresh.Run = session.RunState{Status: "running"}
	message, err := runner.AddUser(context.Background(), fresh, "hello")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"m-7", "m-8", "m-9"} {
		if message.ID == id {
			t.Fatalf("the new chat's first message reused retained id %s", id)
		}
	}
	_, _, _ = runner.Run(context.Background(), fresh, "r1")

	var request map[string]any
	for _, event := range requests {
		if event.SessionID == fresh.ID {
			request, _ = event.Data.(map[string]any)
			break
		}
	}
	if request == nil {
		t.Fatal("the new chat made no model request")
	}
	if count, _ := request["message_count"].(int); count != 2 {
		t.Fatalf("message_count=%v, want 2 (system prompt + hello)", request["message_count"])
	}
	for _, event := range budgets {
		if event.SessionID != fresh.ID {
			continue
		}
		budget, _ := event.Data.(events.Budget)
		if budget.Categories["files"] != 0 || budget.Categories["results"] != 0 || budget.Categories["summary"] != 0 {
			t.Fatalf("new chat budget carries retained context: %+v", budget.Categories)
		}
	}
}

// Item 30u: a chat id held by both an old scratch folder and a visible chat, and
// a journal with no creation record, are each repaired once at launch: three
// openable chats, every record kept, every journal byte kept, and a second
// launch says nothing.
func TestStartupRepairsTwoPlacesAndMissingCreationOnce30u(t *testing.T) {
	for _, scratchNewer := range []bool{false, true} {
		root := t.TempDir()
		cfg := config.Defaults(filepath.Join(root, "workspace"))
		connection := &cfg.Connections[0]
		connections := func(id string) (*config.Connection, bool) { return connection, id == connection.ID }
		chats, scratch := filepath.Join(root, "chats"), filepath.Join(root, "scratch", "s2")
		created := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
		line := func(event events.Event) string { encoded, _ := json.Marshal(event); return string(encoded) + "\n" }
		appended := func(id, ts, text string) string {
			event := events.New(events.MessageAppended, id, "r1", map[string]any{"message": events.Message{ID: id + "-" + text, Role: "user", Category: "history", Content: text}})
			event.TS = ts
			return line(event)
		}
		seed := events.New(events.SessionCreated, "s2", "", map[string]any{"session": map[string]any{"id": "s2", "label": "Two places", "created_at": created.Format(time.RFC3339Nano), "scratch": true, "run": map[string]any{"status": "idle"}}})
		journals := map[string]string{
			"s1": appended("s1", "2026-02-01T10:00:00.000Z", "first") + appended("s1", "2026-02-01T10:05:00.000Z", "second"),
			"s2": line(seed) + appended("s2", "2026-03-04T05:07:00.000Z", "visible"),
		}
		for _, dir := range []string{filepath.Join(chats, "Two places"), scratch} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := chatstore.WriteMetadata(filepath.Join(chats, "Two places"), chatstore.Metadata{ID: "s2", Created: created, Label: "Two places"}); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(chats, "Two places", "visible.txt"), []byte("visible"), 0o600)
		_ = os.WriteFile(filepath.Join(scratch, "old.txt"), []byte("old"), 0o600)
		scratchTime := created.Add(-time.Hour)
		if scratchNewer {
			scratchTime = created.Add(time.Hour)
		}
		if err := os.Chtimes(scratch, scratchTime, scratchTime); err != nil {
			t.Fatal(err)
		}
		cacheDir := ""
		for id, content := range journals {
			path := filepath.Join(chats, id+".jsonl")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			cacheDir = filepath.Join(root, "cache", "projection")
			_ = projection.RecordRestoreFailure(cacheDir, path)
		}
		launch := func() (map[string]*session.Session, string) {
			var output strings.Builder
			log.SetOutput(&output)
			defer log.SetOutput(os.Stderr)
			writers, err := events.NewWriters(filepath.Join(root, "logs"))
			if err != nil {
				t.Fatal(err)
			}
			defer writers.Close()
			if writers.ProjectionCacheDir() != cacheDir {
				t.Fatalf("cache dir %s, want %s", writers.ProjectionCacheDir(), cacheDir)
			}
			bus := events.NewBus()
			bus.SetDurableSink(retainedSink(writers), nil, nil)
			registry := session.NewRegistry(bus, writers, connections, 40, func() config.Config { return cfg })
			registry.SetProfileRoot(root)
			restored, _, err := restoreRetainedChats(writers, registry, bus, 0)
			if err != nil {
				t.Fatal(err)
			}
			byID := map[string]*session.Session{}
			for _, item := range restored {
				byID[item.ID] = item
			}
			return byID, output.String()
		}
		first, output := launch()
		if strings.Contains(output, "was not restored") || strings.Count(output, "startup repair:") != 1 {
			t.Fatalf("newer=%v first launch log:\n%s", scratchNewer, output)
		}
		t.Logf("newer=%v launch log: %s", scratchNewer, output[strings.Index(output, "startup repair:"):])
		if len(first) != 3 || first["s1"] == nil || first["s2"] == nil {
			t.Fatalf("newer=%v restored %d chats: %v", scratchNewer, len(first), first)
		}
		if got := first["s1"].Snapshot(); !strings.HasPrefix(got.CreatedAt, "2026-02-01T10:00:00") || len(got.Messages) != 2 {
			t.Fatalf("s1 created %s with %d messages", got.CreatedAt, len(got.Messages))
		}
		var other *session.Session
		for id, item := range first {
			if id != "s1" && id != "s2" {
				other = item
			}
		}
		keeper, older := first["s2"], other
		if scratchNewer {
			if len(keeper.Snapshot().Messages) != 1 || len(older.Snapshot().Messages) != 1 {
				t.Fatalf("the copied chat lost its messages: s2 %d, %s %d", len(keeper.Snapshot().Messages), older.ID, len(older.Snapshot().Messages))
			}
			keeper, older = other, first["s2"]
		} else if len(keeper.Snapshot().Messages) != 1 {
			t.Fatalf("s2 has %d messages", len(keeper.Snapshot().Messages))
		}
		if data, err := os.ReadFile(filepath.Join(keeper.Workspace, "visible.txt")); err != nil || string(data) != "visible" {
			t.Fatalf("newer=%v visible folder %s: %v", scratchNewer, keeper.Workspace, err)
		}
		if data, err := os.ReadFile(filepath.Join(older.Workspace, "old.txt")); err != nil || string(data) != "old" {
			t.Fatalf("newer=%v old folder %s: %v", scratchNewer, older.Workspace, err)
		}
		if _, err := os.Stat(scratch); !os.IsNotExist(err) {
			t.Fatalf("scratch folder still at the old path: %v", err)
		}
		for id, content := range journals {
			data, err := os.ReadFile(filepath.Join(chats, id+".jsonl"))
			if err != nil || len(data) < len(content) || string(data[:len(content)]) != content {
				t.Fatalf("journal %s lost bytes: %d -> %d (%v)", id, len(content), len(data), err)
			}
		}
		second, output := launch()
		if strings.Contains(output, "was not restored") || strings.Contains(output, "startup repair:") || len(second) != 3 {
			t.Fatalf("newer=%v second launch restored %d:\n%s", scratchNewer, len(second), output)
		}
		for id, item := range first {
			if again := second[id]; again == nil || len(again.Snapshot().Messages) != len(item.Snapshot().Messages) || again.Workspace != item.Workspace {
				t.Fatalf("newer=%v chat %s changed on the second launch", scratchNewer, id)
			}
		}
	}
}
