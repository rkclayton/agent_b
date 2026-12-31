package agent

import (
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/tools"
)

func TestCompactionDropsOnlyEvictedCycleEvidence805(t *testing.T) {
	runner, item, closeServer := backstopFixture(t, nil, func(*config.Config) {})
	defer closeServer()
	conn, _ := runner.connection("main")
	item.SetRunPin("task")
	old := strings.Repeat("read result ", 500)
	item.ReplaceRunMessages([]events.Message{
		{ID: "one", Role: "tool", ToolCallID: "c1", Name: "read_file", Category: "files", Content: old, Tokens: 1500},
		{ID: "two", Role: "tool", ToolCallID: "c2", Name: "read_file", Category: "files", Content: old, Tokens: 1500},
		{ID: "task", Role: "user", Content: "Continue", Tokens: 3},
	})
	guard := newRunGuards(8).withLoopKey(func(_ string, _ map[string]any) string { return "fixture.txt" })
	args := map[string]any{"path": "fixture.txt"}
	guard.Observe("c1", "read_file", args, old, true)
	guard.Observe("c2", "read_file", args, old, true)
	failed := int64(1)
	cmd := tools.CommandOutcome{ID: "cmd1", State: "exited", Exit: &failed, Purpose: "execution", RetryKey: "fixture", RetryTarget: "fixture"}
	guard.ObserveCommand("cmd1", cmd, "")
	x := runState{r: runner, s: item, ctx: t.Context(), connection: conn, runID: "fixture", budget: events.Budget{Ceiling: 6000, UsedEst: 11000}, guards: guard}
	if !x.trimAfterSummary() {
		t.Fatal("no compaction prune")
	}
	for _, m := range item.RunMessages()[:2] {
		if !m.Elided {
			t.Fatal("previous results must be elided")
		}
	}
	if got, _, _ := guard.Observe("c3", "read_file", args, old, true); got != "" {
		t.Fatalf("fresh read reached %q", got)
	}
	cmd.ID = "cmd2"
	if got, _, _ := guard.ObserveCommand("cmd2", cmd, ""); got != "steer" {
		t.Fatalf("failure streak reached %q", got)
	}
	for i := 0; i < 5; i++ {
		reason, _, _ := guard.Observe("next", "read_file", args, old, true)
		if i == 4 && reason != "cycle" {
			t.Fatalf("six reads reached %q", reason)
		}
	}
}
