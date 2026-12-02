package projection

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"harness/internal/events"
)

func TestPreviouslyUncoveredEventsPinWholeProjectionAndPatch2ue(t *testing.T) {
	type pin struct {
		name string
		kind string
		data map[string]any
		want string
	}
	pins := []pin{
		{name: "policy revoked", kind: events.PolicyRevoked, want: "41c0a430b8ec9ec45562f3a788c356c833839b9283e37cf5887c9c33e2fbeac0"},
		{name: "policy denied", kind: events.PolicyDenied, want: "e53e422022f01dbd644d375eceecc2cb2e8a6c828dad1110eb121d7f666257ac"},
		{name: "memory cleared", kind: events.MemoryCleared, data: map[string]any{"dir": "workspace"}, want: "11e916cb3f31371323538760fbc780143f4d111a012866fe7f4eabc1f53b1dfa"},
		{name: "session reopened", kind: events.SessionReopened, want: "887b93809e1afd38dfddb5d59522743ddca2e49fe4d528d866e56f8c02bc65b2"},
		{name: "run queued", kind: events.RunQueued, data: map[string]any{"run_id": "queued-run", "position": 3, "behind": "agent-c"}, want: "37f548c19d7912aeeb3b429a612ea5a89cb55962da4e133039db13c243474800"},
		{name: "run resumed", kind: events.RunResumed, want: "0945349b54f6fca6ca7342c841cf53b4bbd14090181a10a64eef18d4a47f2a05"},
		{name: "model progress", kind: events.ModelProgress, data: map[string]any{"turn": 2, "phase": "thinking"}, want: "8e4c498760379bad01257bb2e4618b06a2c1590618dc25190fda56fb43ce32ef"},
		{name: "tool toggled", kind: events.ToolToggled, data: map[string]any{"name": "shell", "enabled": false}, want: "642904f7600007e8e79ddc83bf1cbc03e605502c1840fae88ce93357042d709a"},
		{name: "message updated", kind: events.MessageUpdated, data: map[string]any{"id": "message-one", "patch": map[string]any{"content": "revised", "tokens": 9, "elided": true, "tool_calls": []any{}}}, want: "d3f2359c7d10e176e62ebb0f781a89217c7d29f78c8d391b334211426fba1a11"},
		{name: "messages reminted", kind: events.MessagesReminted, data: map[string]any{"reminted": []any{map[string]any{"index": 1, "from": "message-one", "to": "message-two"}}}, want: "aba1e07bb931421e27f0e134554fae2bdca5d7fee3edac6d318cee20dd1bbfc0"},
		{name: "cycle detected", kind: events.CycleDetected, want: "13090a6c3d4447333a5a2893cee21c10f77049157d451a859c5d11228be1bdac"},
		{name: "workspace conflict", kind: events.WorkspaceConflict, want: "6892f9cd6911991d48d2fa0b5222a708ba1634557813d10dd8036d006d82d1c1"},
		{name: "compaction summary", kind: events.CompactionSummary, data: map[string]any{"dispatched": true, "usage": map[string]any{"prompt_tokens": 21, "completion_tokens": 8}}, want: "e32daa8d25f2e98be63bbd4e31d782bb3b8ff0e9e7d0236810dc8ed4c451a958"},
	}

	for index, test := range pins {
		t.Run(test.name, func(t *testing.T) {
			state := uncoveredEventPinState(t)
			record := Record{
				Cursor: Cursor{Generation: "pin.events", Offset: int64(100 + index)},
				Event:  events.Event{SessionID: "main", RunID: "run-one", Seq: int64(200 + index), Type: test.kind, Data: test.data},
			}
			next, patch, err := Next(state, record)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(struct {
				Snapshot Snapshot `json:"snapshot"`
				Patch    Patch    `json:"patch"`
			}{next, patch})
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(encoded)
			got := hex.EncodeToString(digest[:])
			if got != test.want {
				t.Fatalf("whole snapshot and patch digest = %s, want %s", got, test.want)
			}
		})
	}
}

func uncoveredEventPinState(t *testing.T) Snapshot {
	t.Helper()
	state := seeded(t)
	state.WorkspaceDir = "workspace"
	state.MemoryContent = "remembered"
	state.Closed = true
	state.RunAsYou = true
	state.Run = Run{Status: "paused", RunID: "run-one", QueuePosition: 2, WaitingBehind: "agent-b"}
	state.Activity.ActiveTool = "shell"
	state.Tools = []Tool{{Name: "shell", Enabled: true, Calls: 4}}
	state.Messages = []events.Message{
		{ID: "message-one", Role: "assistant", Content: "original", Turn: 2},
		{ID: "message-one", Role: "tool", Content: "tool result", ToolCallID: "call-one"},
	}
	state.Chat = []ChatEntry{{Type: "agent", Key: "turn:run-one:2", RunID: "run-one", Turn: 2, Text: "original", ToolCallIDs: []string{"call-one"}}}
	state, _, err := Next(state, Record{Cursor: Cursor{Generation: "pin.events", Offset: 50}, Event: events.Event{
		SessionID: "main", Type: events.PolicyApproved, Data: map[string]any{
			"root": "workspace", "hash": "policy-hash",
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// Item 2wg: a steer is a chat notice and raises no alarm; the cycle decision still does.
func TestLoopSteerIsANoticeWithoutTheAlarm2wg(t *testing.T) {
	state := uncoveredEventPinState(t)
	next, _, err := Next(state, Record{Cursor: Cursor{Generation: "pin.events", Offset: 300}, Event: events.Event{SessionID: "main", RunID: "run-one", Seq: 300, Type: events.CycleDetected, Data: map[string]any{"stage": "steer", "name": "list_dir", "line": "list_dir on chat has given the same result 3 times"}}})
	if last := next.Chat[len(next.Chat)-1]; err != nil || next.Activity.DispatchAlarm || last.Type != "notice" || last.Event == nil || last.Event.Type != events.CycleDetected {
		t.Fatalf("alarm=%v last=%+v err=%v", next.Activity.DispatchAlarm, last, err)
	}
	cycle, _, err := Next(state, Record{Cursor: Cursor{Generation: "pin.events", Offset: 301}, Event: events.Event{SessionID: "main", RunID: "run-one", Seq: 301, Type: events.CycleDetected}})
	if err != nil || !cycle.Activity.DispatchAlarm || len(cycle.Chat) != len(state.Chat) {
		t.Fatalf("cycle alarm=%v chat=%d err=%v", cycle.Activity.DispatchAlarm, len(cycle.Chat), err)
	}
}
