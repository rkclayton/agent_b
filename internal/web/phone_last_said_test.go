package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"harness/internal/events"
	"harness/internal/projection"
)

func TestPairedChatListKeepsLastWordsAfterToolResult(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(writers.WriteRecord, server.projector.Apply, server.projector.MarkStale)
	chat, err := registry.Create("Fixture", server.ConfigSnapshot().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.projector.Snapshot(writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	publish := func(kind string, data any) {
		t.Helper()
		server.bus.Publish(events.New(kind, chat.ID, "fixture-run", data))
	}
	publish(events.MessageAppended, events.MessageAppendData{Message: events.Message{ID: "fixture-ask", Role: "user", Content: "Fixture question."}})
	publish(events.ModelResponse, map[string]any{"turn": 1, "content": "Opening line.\n  The fixture is ready.  ", "reasoning": "fixture hidden reasoning"})
	publish(events.ToolCallEvent, map[string]any{"call_id": "fixture-call", "name": "read_file", "args": map[string]any{"path": "fixture-private.txt"}})
	publish(events.ToolResult, map[string]any{"call_id": "fixture-call", "name": "read_file", "ok": true, "preview": "fixture tool output"})
	view, ok := server.projector.CurrentChat(chat.ID, true)
	if !ok || len(view.Chat) == 0 || view.Chat[len(view.Chat)-1].Type != "tool" {
		t.Fatal("fixture must end in a tool row")
	}
	desktop, err := json.Marshal(server.firstScreenSessions(map[string]projection.Snapshot{chat.ID: view}, "-"))
	if err != nil || strings.Contains(string(desktop), "last_said") {
		t.Fatalf("desktop list exposed phone-only field: %v", err)
	}
	answer := dispatch(t, server, `{"v":1,"kind":"request","id":"last-said","route":"state","body":{}}`)
	var state struct {
		Sessions map[string]struct {
			LastSaid *string `json:"last_said"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(answer.Body, &state); err != nil || answer.Status != 200 ||
		state.Sessions[chat.ID].LastSaid == nil || *state.Sessions[chat.ID].LastSaid != "The fixture is ready." {
		t.Fatalf("phone list omitted the latest finished line: %d, %v", answer.Status, err)
	}
	device := &recordingDevice{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.streamUnitsToDeviceOpening(ctx, device, nil, newPhoneStreamState())
	}()
	defer func() { cancel(); <-done }()
	joined := device.waitFor(t, "paired list row", func(unit map[string]any) bool {
		return unit["kind"] == "snapshot" && unit["session_id"] == chat.ID
	})
	row := joined["data"].(map[string]any)
	if row["last_said"] != "The fixture is ready." {
		t.Fatal("join sent a different snippet from state")
	}
	publish(events.MessageAppended, events.MessageAppendData{Message: events.Message{ID: "fixture-next", Role: "user", Content: "A later fixture question."}})
	device.waitFor(t, "new last words in paired list upsert", func(unit map[string]any) bool {
		envelope, _ := unit["data"].(map[string]any)
		data, _ := envelope["data"].(map[string]any)
		session, _ := data["session"].(map[string]any)
		return envelope["type"] == events.ChatListPatch && data["operation"] == "upsert" &&
			session["id"] == chat.ID && session["last_said"] == "A later fixture question."
	})
}
