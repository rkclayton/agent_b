package projection

import (
	"reflect"
	"testing"

	"harness/internal/events"
)

func TestSwitchNoticesCoalesceBetweenChatMessages3dl(t *testing.T) {
	original := events.ChatRoute{AgentID: "agent_b", AgentName: "Agent_b", ConnectionID: "flash", ConnectionLabel: "Flash", Model: "qwen3.8-flash-next"}
	other := original
	other.ConnectionID, other.ConnectionLabel, other.Model = "other", "Other", "qwen4-35b-a3b"
	selected := other
	selected.AgentID, selected.AgentName = "alternate-agent", "Review Agent"
	selected.ConnectionID, selected.ConnectionLabel = "alternate-model", "Alternate"

	state := seeded(t)
	var seq int64 = 1
	apply := func(kind string, data any) {
		t.Helper()
		seq++
		var err error
		state, _, err = Next(state, Record{
			Cursor: Cursor{Generation: "switch.events", Offset: seq},
			Event:  events.Event{Seq: seq, SessionID: state.ID, Type: kind, Data: data},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	message := func(id string) {
		apply(events.MessageAppended, events.MessageAppendData{Message: events.Message{ID: id, Role: "user", Content: "Continue"}})
	}
	pick := func(before, after events.ChatRoute) {
		apply(events.SessionUpdated, map[string]any{
			"agent_id": after.AgentID, "agent_name": after.AgentName, "connection_id": after.ConnectionID,
			"notice": "Recorded selection", "notice_kind": "switched",
			"route_change": events.ChatRouteChange{Before: before, After: after},
		})
	}
	notices := func() []string {
		var lines []string
		for _, entry := range state.Chat {
			if entry.routeChange != nil {
				lines = append(lines, entry.Text)
			}
		}
		return lines
	}

	message("first")
	pick(original, other)
	pick(other, original)
	if got := notices(); len(got) != 0 {
		t.Fatalf("return to the original route left %q", got)
	}
	pick(original, selected)
	want := "Agent · Agent_b → Review Agent · Model · qwen3.8-flash-next → qwen4-35b-a3b"
	if got := notices(); !reflect.DeepEqual(got, []string{want}) {
		t.Fatalf("three recorded choices drew %q", got)
	}

	agentOnly := selected
	agentOnly.AgentID, agentOnly.AgentName = "agent_b", "Agent_b"
	pick(selected, agentOnly)
	if got := notices(); !reflect.DeepEqual(got, []string{"Model · qwen3.8-flash-next → qwen4-35b-a3b"}) {
		t.Fatalf("partial return drew %q", got)
	}
	message("second")
	pick(agentOnly, selected)
	if got := notices(); !reflect.DeepEqual(got, []string{"Model · qwen3.8-flash-next → qwen4-35b-a3b", "Agent · Agent_b → Review Agent"}) {
		t.Fatalf("a choice in a new message gap drew %q", got)
	}
}
