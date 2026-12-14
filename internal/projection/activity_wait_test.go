package projection

import (
	"testing"
	"time"

	"harness/internal/events"
)

func TestRunWaitChangesWithoutAnIdlePatch35r(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	state := Empty("fixture-session")
	var repeatSince int64
	for i, step := range []struct {
		event, kind, status string
		data                map[string]any
		repeat              bool
	}{
		{events.RunQueued, "model_queued", "queued", nil, false},
		{events.RunQueued, "model_queued", "queued", map[string]any{"position": 2}, true},
		{events.RunStarted, "", "running", nil, false},
		{events.Stage, "compacting", "running", map[string]any{"stage": "compact", "state": "enter"}, false},
		{events.Stage, "", "running", map[string]any{"stage": "compact", "state": "exit"}, false},
		{events.ModelRequest, "model_waiting", "running", map[string]any{"turn": 1}, false},
		{events.Stage, "model_waiting", "running", map[string]any{"stage": "call_model", "state": "enter"}, true},
		{events.ModelRetry, "model_retry", "running", map[string]any{"reason": "model_connection", "attempt": 2, "max_attempts": 4}, false},
		{events.ModelBusy, "model_retry", "running", map[string]any{"detail": "model unreachable · trying again · try 2 of 4"}, true},
		{events.ModelBusy, "model_waiting", "running", map[string]any{"detail": "connected; waiting for model response"}, false},
		{events.ModelDelta, "model_thinking", "running", map[string]any{"kind": "reasoning", "turn": 1, "text": "Thinking"}, false},
		{events.ModelDelta, "model_thinking", "running", map[string]any{"kind": "reasoning", "turn": 1, "text": " more"}, true},
		{events.ModelDelta, "", "running", map[string]any{"kind": "tool_call", "turn": 1}, false},
		{events.ToolCallEvent, "", "running", map[string]any{"call_id": "fixture-tool", "name": "read_file"}, false},
		{events.ApprovalRequired, "", "paused", map[string]any{"kind": "question", "call_id": "fixture-tool"}, false},
		{events.RunQueued, "model_queued", "queued", map[string]any{"resuming": true}, false},
		{events.RunResumed, "", "running", nil, false},
		{events.RunStopped, "", "idle", map[string]any{"reason": "done"}, false},
	} {
		at := start.Add(time.Duration(i) * time.Second)
		event := events.New(step.event, state.ID, "fixture-run", step.data)
		event.TS = at.Format(time.RFC3339Nano)
		var err error
		state, _, err = Next(state, Record{Event: event, Cursor: Cursor{Generation: "fixture", Offset: int64(i + 1)}})
		if err != nil {
			t.Fatal(err)
		}
		if state.Run.Status != step.status {
			t.Fatalf("%s: status = %q, want %q", step.event, state.Run.Status, step.status)
		}
		if step.kind == "" {
			if state.Activity.Wait != nil {
				t.Fatalf("%s: wait should clear: %+v", step.event, state.Activity.Wait)
			}
			if step.status == "running" && state.Activity.Stage == "" && state.Activity.ActiveTool == "" {
				t.Fatalf("%s: running with no stage or tool", step.event)
			}
			continue
		}
		since := at.UnixMilli()
		if step.repeat {
			since = repeatSince
		}
		wait := state.Activity.Wait
		if wait == nil || wait.Kind != step.kind || wait.SinceMS != since {
			t.Fatalf("%s: wait = %+v, want kind %q since %d", step.event, wait, step.kind, since)
		}
		if step.kind == "model_retry" && (wait.Attempt != 2 || wait.Of != 4) {
			t.Fatalf("retry count = %+v, want 2 of 4", wait)
		}
		repeatSince = since
	}
}
