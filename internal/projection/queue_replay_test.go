package projection

import (
	"harness/internal/events"
	"testing"
)

func TestOldQueueReplayAfterConsumption(t *testing.T) {
	queued := func(id string, pos int) events.Event {
		return events.New(events.MessageQueued, "s", "", map[string]any{"message_id": id, "position": pos})
	}
	start := func(id string) events.Event {
		return events.New(events.RunStarted, "s", "r1", map[string]any{"user_message_id": id})
	}
	for _, tc := range []struct {
		name string
		log  []events.Event
		want string
	}{
		{"model wait without zero", []events.Event{queued("a", 1), start("a")}, ""},
		{"already delivered before start", []events.Event{queued("a", 1), queued("b", 2), queued("a", 0), start("a")}, "b"},
		{"later fresh queue during same run", []events.Event{start("r"), queued("a", 1), queued("b", 1), queued("b", 0)}, ""},
		{"unread after another start", []events.Event{queued("a", 1), start("b")}, "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := Empty("s")
			for i, e := range tc.log {
				var err error
				e.Seq = int64(i + 1)
				state, _, err = Next(state, Record{Cursor: Cursor{Generation: "fixture", Offset: e.Seq}, Event: e})
				if err != nil {
					t.Fatal(err)
				}
			}
			if len(state.QueuedMessageIDs) != state.QueuedMessages || state.QueuedMessages != len(tc.want) || tc.want != "" && state.QueuedMessageIDs[0] != tc.want {
				t.Fatalf("count %d IDs %v, want %q", state.QueuedMessages, state.QueuedMessageIDs, tc.want)
			}
		})
	}
}
