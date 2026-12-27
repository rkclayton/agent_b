package contextmgr

import (
	"fmt"
	"strings"
	"testing"

	"harness/internal/events"
	"harness/internal/session"
)

func TestFreshCompactionRefreshesLatestRangeWithinQuarter(t *testing.T) {
	read := func(id, path string, line int) []events.Message {
		return []events.Message{
			{ID: "a" + id, Role: "assistant", ToolCalls: []events.ToolCall{{ID: id, Name: "read_file", Arguments: fmt.Sprintf(`{"path":%q,"line":%d,"lines":1}`, path, line)}}},
			{ID: "r" + id, Role: "tool", Name: "read_file", Category: "files", ToolCallID: id, Content: "stale", Tokens: 900},
		}
	}
	messages := append(read("1", "edit.go", 3), read("2", "gone.go", 8)...)
	messages = append(messages, read("3", "edit.go", 12)...)
	messages = append(messages, events.Message{ID: "next", Role: "user", Content: "Continue", Tokens: 10})
	chat := &session.Session{Messages: messages}
	bus := events.NewBus()
	var row map[string]any
	bus.SetObserver(func(event events.Event) {
		if event.Type == events.Compaction {
			row = event.Data.(map[string]any)
		}
	})
	id := 0
	var attempted []string
	result := New(bus).Compact(t.Context(), chat, "new", OneRuleInput{
		Used: 2900, Window: 3100, Fixed: 100, SummaryPct: .65, Pin: "next", Interrupted: true, HandOffID: "summary",
		MessageID: func() string { id++; return fmt.Sprint("m-", id) },
		RefreshRead: func(arguments string, budget int) (string, bool) {
			attempted = append(attempted, arguments)
			if strings.Contains(arguments, "edit.go") {
				return "12: current", true
			}
			return "", false
		},
	})
	if !result.Changed || len(attempted) != 2 || !strings.Contains(attempted[0], `"line":12`) {
		t.Fatalf("result %+v, reads %v", result, attempted)
	}
	if row["files_restored"] != 1 || row["files_without_read"] != 1 || fmt.Sprint(row["files_without_read_named"]) != "[gone.go]" {
		t.Fatalf("compaction event %+v", row)
	}
	if result.AfterChangeable > 750 || !hasExact(chat.RunMessages(), "m-3", "12: current") {
		t.Fatalf("context tokens %d, messages %+v", result.AfterChangeable, chat.RunMessages())
	}
}

func TestLegacyToolOnlyRowConsumesContextAtCompaction(t *testing.T) {
	message := events.Message{Role: "assistant", ToolCalls: []events.ToolCall{{
		ID: "read-1", Name: "read_file", Arguments: `{"path":"large.go","line":7000,"lines":100}`,
	}}}
	if got := tokenSum([]events.Message{message}); got <= 10 {
		t.Fatalf("tool-only row costs %d tokens", got)
	}
}
