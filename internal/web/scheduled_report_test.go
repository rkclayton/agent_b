package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"harness/internal/chats"
	"harness/internal/cron"
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
)

func TestPhoneProjectsOneCommittedScheduleReport37j(t *testing.T) {
	fixture := newAgentConnectionFixture(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	server, item := fixture.server, fixture.session
	store := projection.NewStore()
	server.SetProjection(store, fixture.writers)
	server.bus.SetSink(nil)
	server.bus.SetDurableSink(fixture.writers.WriteRecord, store.Apply, store.MarkStale)
	manager := cron.New(t.TempDir(), nil, nil)
	server.SetSchedules(manager)
	owner := chats.ScheduleOwner(item)
	reply, err := manager.Apply(t.Context(), cron.Args{Action: "create", Schedule: "daily at 12:00", Prompt: "fixture", Owner: &owner})
	if err != nil {
		t.Fatal(err)
	}
	post := func(kind string, data any) {
		t.Helper()
		if _, err := server.bus.PublishWithError(events.New(kind, item.ID, "fixture-run", data)); err != nil {
			t.Fatal(err)
		}
	}
	post(events.ModelResponse, map[string]any{"turn": 1, "content": "", "tool_calls": []events.ToolCall{{ID: "fixture-write", Name: "schedule_state"}}})
	post(events.ToolCallEvent, map[string]any{"turn": 1, "call_id": "fixture-write", "name": "schedule_state", "args": map[string]any{"action": "append"}})
	post(events.MessageAppended, events.MessageAppendData{Message: events.Message{ID: "fixture-draft", Role: "assistant", Turn: 1, Content: "Fixture final answer.", ScheduledDraft: true}})
	post(events.ToolResult, map[string]any{"turn": 1, "call_id": "fixture-write", "name": "schedule_state", "ok": true, "preview": "fixture state staged"})
	read := func(requestID string, want int) {
		t.Helper()
		pair := fmt.Sprintf(`{"v":1,"kind":"request","id":%q,"route":"chat.open","body":{"session_id":%q}}`, requestID, item.ID)
		response := dispatch(t, server, pair)
		var body struct{ Snapshot projection.Snapshot }
		if response.Status != http.StatusOK || json.Unmarshal(response.Body, &body) != nil {
			t.Fatalf("phone request failed: %d", response.Status)
		}
		count, tool := 0, false
		for _, entry := range body.Snapshot.Chat {
			if entry.Type == "agent" && entry.Text == "Fixture final answer." {
				count++
			}
			if entry.Type == "tool" && entry.CallID == "fixture-write" {
				tool = true
			}
		}
		if count != want || !tool {
			t.Fatalf("phone got %d report rows, want %d, tool evidence %t", count, want, tool)
		}
	}
	read("during", 0)
	result := cron.Result{RunID: "fixture-run", Occurrence: "0000000000000001", Answer: "Fixture final answer.", Turn: 2}
	ownerMatched := false
	server.WithScheduleOwner(*reply.Job.Owner, func(_ *session.Session) { ownerMatched = true })
	if !ownerMatched {
		t.Fatal("the fixture did not bind the current profile and chat")
	}
	for attempt := range 2 {
		result.Replayed = attempt > 0
		if err := server.PublishOwnedScheduleReport(reply.Job, result); err != nil {
			t.Fatal(err)
		}
	}
	if !store.HasChatKey(item.ID, "scheduled-report:0000000000000001:final") {
		state, _ := store.CurrentChat(item.ID, true)
		t.Fatalf("the live report was not projected: stale=%t reason=%q", state.Stale, state.StaleReason)
	}
	read("live", 1)
	server.SetProjection(projection.NewStore(), fixture.writers)
	read("reopened", 1)
}
