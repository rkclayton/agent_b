package projection

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"harness/internal/events"
)

func TestApprovalParallelTurn2PinProjectsPendingDecision(t *testing.T) {
	snapshot := projectPin(t, "approval-parallel-turn2.events")
	if snapshot.PendingApproval == nil || snapshot.PendingApproval.Event == nil {
		t.Fatal("turn-two parallel approval was not projected as pending")
	}
	data := eventMap(snapshot.PendingApproval.Event.Data)
	if data["call_id"] != "shell-2" || data["name"] != "shell.operator_command" || snapshot.Run.Status != "paused" {
		t.Fatalf("pending=%+v run=%+v", snapshot.PendingApproval, snapshot.Run)
	}
	if len(snapshot.Chat) < 7 || snapshot.Chat[len(snapshot.Chat)-1].Key != snapshot.PendingApproval.Key {
		t.Fatalf("approval missing from durable Chat projection: %+v", snapshot.Chat)
	}
}

func TestQueuedMessageCountReconstructsFromDurableEvents(t *testing.T) {
	state := Empty("session")
	for index, event := range []events.Event{
		events.New(events.MessageQueued, "session", "", map[string]any{"message_id": "m-1", "position": 1}),
		events.New(events.MessageQueued, "session", "", map[string]any{"message_id": "m-2", "position": 2}),
		events.New(events.RunStarted, "session", "r1", map[string]any{"run_id": "r1", "user_message_id": "m-1"}),
	} {
		event.Seq = int64(index + 1)
		var err error
		state, _, err = Next(state, Record{Cursor: Cursor{Generation: "queue.events", Offset: int64(index + 1)}, Event: event})
		if err != nil {
			t.Fatal(err)
		}
	}
	if state.QueuedMessages != 1 || state.Run.RunID != "r1" || state.Run.Status != "running" {
		t.Fatalf("replayed queue state=%+v queued=%d", state.Run, state.QueuedMessages)
	}
}

func TestQueuedMessagePositionZeroRemovesOnlyThatQueuedTurn2tl(t *testing.T) {
	state := Empty("session")
	for index, event := range []events.Event{
		events.New(events.MessageQueued, "session", "", map[string]any{"message_id": "m-1", "position": 1}),
		events.New(events.MessageQueued, "session", "", map[string]any{"message_id": "m-2", "position": 2}),
		events.New(events.MessageQueued, "session", "", map[string]any{"message_id": "m-1", "position": 0}),
	} {
		event.Seq = int64(index + 1)
		var err error
		state, _, err = Next(state, Record{Cursor: Cursor{Generation: "queue.events", Offset: int64(index + 1)}, Event: event})
		if err != nil {
			t.Fatal(err)
		}
	}
	if state.QueuedMessages != 1 || len(state.QueuedMessageIDs) != 1 || state.QueuedMessageIDs[0] != "m-2" {
		t.Fatalf("queued=%d ids=%v", state.QueuedMessages, state.QueuedMessageIDs)
	}
}

func TestQueuedDeliveryPreservesTranscriptPosition2zf(t *testing.T) {
	queued := events.Message{ID: "m2", Role: "user", Content: "next question"}
	state := Empty("fixture")
	tape := []events.Event{
		events.New(events.MessageAppended, "fixture", "", map[string]any{"message": queued}),
		events.New(events.MessageQueued, "fixture", "", map[string]any{"message_id": "m2", "position": 1}),
		events.New(events.ModelRequest, "fixture", "run", map[string]any{"turn": 1}),
		events.New(events.MessageAppended, "fixture", "run", map[string]any{"message": events.Message{ID: "m3", Role: "assistant", Turn: 1, Content: "current answer"}}),
		events.New(events.MessageRemoved, "fixture", "", map[string]any{"id": "m2", "reason": "queued_delivery"}),
		events.New(events.MessageAppended, "fixture", "", map[string]any{"message": queued}),
		events.New(events.MessageQueued, "fixture", "", map[string]any{"message_id": "m2", "position": 0}),
	}
	for i, event := range tape {
		var err error
		state, err = NextState(state, Record{Event: event})
		if err != nil {
			t.Fatal(err)
		}
		var count int
		for _, row := range state.Chat {
			if row.Key == "message:m2" {
				count++
			}
		}
		if count != 1 || state.Chat[0].Key != "message:m2" {
			t.Fatalf("event %d (%s) moved the queued row: %+v", i, event.Type, state.Chat)
		}
	}
	if len(state.Messages) != 2 || state.Messages[1].ID != "m2" || len(state.QueuedMessageIDs) != 0 {
		t.Fatalf("model history or queued status did not advance: %+v / %v", state.Messages, state.QueuedMessageIDs)
	}
}

func TestQueuedMessageIDsReachLiveProjectionPatches2tl(t *testing.T) {
	state := Empty("session")
	queued := events.New(events.MessageQueued, "session", "", map[string]any{"message_id": "m-1", "position": 1})
	queued.Seq = 1
	next, patch, err := Next(state, Record{Cursor: Cursor{Generation: "queue.events", Offset: 1}, Event: queued})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, operation := range patch.Operations {
		if operation.Path == "/queued_message_ids" {
			found = true
		}
	}
	if !found || len(next.QueuedMessageIDs) != 1 || next.QueuedMessageIDs[0] != "m-1" {
		t.Fatalf("live patch omitted queued ids: operations=%+v ids=%v", patch.Operations, next.QueuedMessageIDs)
	}
}

func TestReplayReconstructsSupersededDecisionAndNewestPendingCard(t *testing.T) {
	state := Empty("session")
	inputs := []events.Event{
		events.New(events.ApprovalRequired, "session", "r1", map[string]any{"call_id": "first", "name": "read_file.operator_override", "boundary_escape": true}),
		events.New(events.ApprovalDecided, "session", "r1", map[string]any{"call_id": "first", "decision": "superseded"}),
		events.New(events.ApprovalRequired, "session", "r1", map[string]any{"call_id": "second", "name": "shell.operator_override", "boundary_escape": true}),
	}
	for index, event := range inputs {
		event.Seq = int64(index + 1)
		var err error
		state, _, err = Next(state, Record{Cursor: Cursor{Generation: "approval.events", Offset: int64(index + 1)}, Event: event})
		if err != nil {
			t.Fatal(err)
		}
	}
	if state.PendingApproval == nil || stringValue(eventMap(state.PendingApproval.Event.Data)["call_id"]) != "second" {
		t.Fatalf("pending=%+v", state.PendingApproval)
	}
	if len(state.Chat) != 2 || state.Chat[0].Decision != "superseded" || state.Chat[1].Decision != "" {
		t.Fatalf("chat=%+v", state.Chat)
	}
}

func TestStopPreservesChatPinAndDismissesPendingDecision(t *testing.T) {
	snapshot := projectPin(t, "stop-preserves-chat.events")
	if snapshot.PendingApproval != nil || snapshot.Run.Status != "idle" || snapshot.Run.LastStopReason != "user_stop" {
		t.Fatalf("pending=%+v run=%+v", snapshot.PendingApproval, snapshot.Run)
	}
	if len(snapshot.Messages) != 5 || len(snapshot.Chat) < 7 || snapshot.Chat[0].Text != "keep this visible" {
		t.Fatalf("messages=%d chat=%+v", len(snapshot.Messages), snapshot.Chat)
	}
	dismissed := false
	for _, entry := range snapshot.Chat {
		if entry.Event != nil && entry.Event.Type == "approval.required" && entry.Decision == "dismissed" {
			dismissed = true
		}
	}
	if !dismissed {
		t.Fatalf("dismissed approval missing from retained Chat: %+v", snapshot.Chat)
	}
}

func TestParallelCancellationUpdatesChatRowsWithoutReplacingTranscript(t *testing.T) {
	before := []ChatEntry{
		{Type: "user", Key: "message:user", Text: "keep this visible"},
		{Type: "tool", Key: "tool:shell", Text: "running"},
		{Type: "tool", Key: "tool:list", Text: "running"},
		{Type: "tool", Key: "tool:read", Text: "running"},
	}
	after := append([]ChatEntry(nil), before...)
	after[1].Text, after[2].Text, after[3].Text = "canceled", "canceled", "canceled"
	operations := diffChat(before, after)
	if len(operations) != 3 {
		t.Fatalf("operations=%+v", operations)
	}
	for _, operation := range operations {
		if operation.Op != "upsert" || operation.Path == "/chat" {
			t.Fatalf("parallel cancellation replaced Chat: %+v", operations)
		}
	}
}

func projectPin(t *testing.T, name string) Snapshot {
	t.Helper()
	path := filepath.Join("testdata", "pins", "sources", name)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := ProjectFileState(path, info.Size())
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

// Item 2q2 (b): a card refused because nobody answered it stays in the chat and
// says so, so he reads in the morning what was asked.
func TestAnUnansweredCardStaysInTheChatAsUnanswered2q2(t *testing.T) {
	state := Empty("session")
	for index, event := range []events.Event{
		events.New(events.ApprovalRequired, "session", "r1", map[string]any{"call_id": "c1", "name": "shell", "args": map[string]any{"command": "Get-Process"}}),
		events.New(events.ApprovalDecided, "session", "r1", map[string]any{"call_id": "c1", "name": "shell", "decision": "deny", "unanswered": true}),
	} {
		event.Seq = int64(index + 1)
		var err error
		state, _, err = Next(state, Record{Cursor: Cursor{Generation: "unanswered.events", Offset: int64(index + 1)}, Event: event})
		if err != nil {
			t.Fatal(err)
		}
	}
	if state.PendingApproval != nil || len(state.Chat) == 0 || state.Chat[len(state.Chat)-1].Decision != "unanswered" {
		t.Fatalf("the refused card must stay, marked unanswered: pending=%+v chat=%+v", state.PendingApproval, state.Chat)
	}
}

// Item 30g: a paused run says why it waits, in one fixed word a phone can show, and the
// word goes when the run is no longer paused.
func TestPausedRunSaysWhyItWaits30g(t *testing.T) {
	for _, step := range []struct {
		name string
		kind string
		data map[string]any
		want string
	}{
		{"tool approval", events.ApprovalRequired, map[string]any{"call_id": "c1", "name": "shell", "kind": "shell"}, "approval"},
		{"question", events.ApprovalRequired, map[string]any{"call_id": "c2", "name": "ask", "kind": "question"}, "answer"},
		{"credential approval", events.ApprovalRequired, map[string]any{"call_id": "c3", "name": "credential", "kind": "credential"}, "credential"},
		{"credential setup", events.Stage, map[string]any{"stage": "wait_user", "state": "enter", "credential_setup": true}, "credential"},
	} {
		state := Empty("session")
		for index, event := range []events.Event{
			events.New(events.RunStarted, "session", "r1", map[string]any{"run_id": "r1"}),
			events.New(step.kind, "session", "r1", step.data),
			events.New(events.RunStopped, "session", "r1", map[string]any{"reason": "done"}),
		} {
			event.Seq = int64(index + 1)
			var err error
			state, _, err = Next(state, Record{Cursor: Cursor{Generation: "pause.events", Offset: int64(index + 1)}, Event: event})
			if err != nil {
				t.Fatal(err)
			}
			if index == 1 && (state.Run.Status != "paused" || state.Run.PausedFor != step.want) {
				t.Fatalf("%s: run=%+v, want paused for %q", step.name, state.Run, step.want)
			}
		}
		if state.Run.PausedFor != "" {
			t.Fatalf("%s: a stopped run still says paused_for=%q", step.name, state.Run.PausedFor)
		}
	}
}

func TestPauseKeepsAccumulatedWorkTime323(t *testing.T) {
	for _, card := range []struct{ name, kind, reason string }{
		{"read_file.operator_override", "file", "approval"},
		{"write_file", "tool", "approval"},
		{"ask", "question", "answer"},
		{"credential", "credential", "credential"},
	} {
		t.Run(card.name, func(t *testing.T) {
			state := Empty("session")
			base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			var offset int64
			apply := func(seconds int, kind string, data map[string]any) {
				t.Helper()
				offset++
				event := events.Event{Seq: offset, TS: base.Add(time.Duration(seconds) * time.Second).Format(time.RFC3339Nano),
					SessionID: "session", RunID: "run", Type: kind, Data: data}
				var err error
				state, _, err = Next(state, Record{Cursor: Cursor{Generation: "pause.events", Offset: offset}, Event: event})
				if err != nil {
					t.Fatal(err)
				}
			}
			apply(0, events.RunStarted, map[string]any{"work_clock": true})
			approval := map[string]any{"call_id": "card", "name": card.name, "kind": card.kind}
			apply(10, events.ApprovalRequired, approval)
			apply(60, events.ToolProgress, map[string]any{"line": "fixture"})
			if state.Run.Status != "paused" || state.Run.PausedFor != card.reason || state.Activity.WorkedMS != 10000 {
				t.Fatalf("paused state: %s / %s / %d ms", state.Run.Status, state.Run.PausedFor, state.Activity.WorkedMS)
			}
			apply(70, events.ApprovalDecided, map[string]any{"call_id": "card", "decision": "approve"})
			if state.Activity.WaitedMS != 60000 || state.Activity.WorkedMS != 0 {
				t.Fatalf("resumed clock: waited %d ms, frozen at %d ms", state.Activity.WaitedMS, state.Activity.WorkedMS)
			}
			apply(80, events.ApprovalRequired, approval)
			if state.Activity.WorkedMS != 20000 {
				t.Fatalf("second pause worked = %d ms", state.Activity.WorkedMS)
			}
		})
	}
}

func TestSkipPermissionProjection3bm(t *testing.T) {
	state := Empty("chat")
	for i, event := range []events.Event{
		events.New(events.SessionUpdated, "chat", "", map[string]any{"permissions": "skip"}),
		events.New(events.ApprovalDecided, "chat", "r1", map[string]any{"call_id": "direct", "decision": "session", "auto_allowed": true, "what": "folder"}),
		events.New(events.ApprovalRequired, "chat", "r1", map[string]any{"call_id": "pending", "name": "credential"}),
		events.New(events.ApprovalDecided, "chat", "r1", map[string]any{"call_id": "pending", "decision": "session", "auto_allowed": true, "what": "stored login"}),
	} {
		event.Seq = int64(i + 1)
		var err error
		state, _, err = Next(state, Record{Cursor: Cursor{Generation: "chat", Offset: int64(i + 1)}, Event: event})
		if err != nil {
			t.Fatal(err)
		}
	}
	if state.Permissions != "skip" || state.PendingApproval != nil || len(state.Chat) != 3 || state.Chat[1].Decision != "session" {
		t.Fatalf("unexpected projection: mode=%s, pending=%v, chat=%+v", state.Permissions, state.PendingApproval, state.Chat)
	}
}

// item 3by: the chat's thinking level is journaled, replays, reaches a phone as a patch
// operation, and an empty value returns it to the agent's setting.
func TestAChatThinkingLevelReplaysAndPatches3by(t *testing.T) {
	state := Empty("chat")
	var patch Patch
	for i, level := range []string{"low", ""} {
		event := events.New(events.SessionUpdated, "chat", "", map[string]any{"session_id": "chat", "thinking": level})
		event.Seq = int64(i + 1)
		var err error
		state, patch, err = Next(state, Record{Cursor: Cursor{Generation: "chat", Offset: int64(i + 1)}, Event: event})
		if err != nil {
			t.Fatal(err)
		}
		patched := false
		for _, operation := range patch.Operations {
			patched = patched || operation.Path == "/thinking"
		}
		if state.Thinking != level || !patched {
			t.Fatalf("level %q: projected %q, operations %+v", level, state.Thinking, patch.Operations)
		}
	}
}
