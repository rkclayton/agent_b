package projection

import (
	"testing"
	"time"

	"harness/internal/events"
)

// Item 357 checks 2, 3 and 6: two helpers that start together and report interleaved each keep
// their own start; one that finishes leaves; the list rebuilds from the journal's durable events.
func TestEachHelperKeepsItsOwnTime357(t *testing.T) {
	start := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	offset := int64(10)
	at := func(state Snapshot, seconds int, data map[string]any) Snapshot {
		offset++
		event := events.Event{SessionID: "main", RunID: "r1", Type: events.DelegatedUsage, TS: start.Add(time.Duration(seconds) * time.Second).Format(time.RFC3339Nano), Data: data}
		next, _, err := Next(state, Record{Cursor: Cursor{Generation: "live", Offset: offset}, Event: event})
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	state := seeded(t)
	state.Run.Status = "running"
	durable := []map[string]any{{"child_id": "a", "status": "running"}, {"child_id": "b", "status": "running"}}
	state = at(state, 0, durable[0])
	state = at(state, 0, durable[1])
	for second := 1; second <= 30; second++ {
		state = at(state, second, map[string]any{"child_id": "a", "status": "running", "stage": "call_model", "live": true, "rate": 40})
		state = at(state, second, map[string]any{"child_id": "b", "status": "running", "tool": "read_file", "target": "x", "live": true})
	}
	helpers := state.Activity.Helpers
	if len(helpers) != 2 || helpers[0].StartedAt != start.UnixMilli() || helpers[1].StartedAt != start.UnixMilli() || helpers[0].Rate != 40 || helpers[1].Tool != "read_file" {
		t.Fatalf("helpers=%+v", helpers)
	}
	// a tool between answers keeps the last speed
	state = at(state, 31, map[string]any{"child_id": "a", "status": "running", "tool": "search", "live": true})
	if state.Activity.Helpers[0].Rate != 40 || state.Activity.Helpers[0].Tool != "search" {
		t.Fatalf("helper a=%+v", state.Activity.Helpers[0])
	}
	state = at(state, 32, map[string]any{"child_id": "b", "status": "completed", "tokens": 500, "rate": 30})
	if len(state.Activity.Helpers) != 1 || state.Activity.Helpers[0].ID != "a" || state.Activity.Helpers[0].StartedAt != start.UnixMilli() {
		t.Fatalf("after b finished: %+v", state.Activity.Helpers)
	}
	// reopened mid-run: only the durable start events are in the journal
	replayed := seeded(t)
	replayed.Run.Status = "running"
	replayed = at(replayed, 0, durable[0])
	replayed = at(replayed, 0, durable[1])
	if len(replayed.Activity.Helpers) != 2 || replayed.Activity.Helpers[1].StartedAt != start.UnixMilli() {
		t.Fatalf("replayed helpers=%+v", replayed.Activity.Helpers)
	}
	// bounded
	for index := range 20 {
		state = at(state, 40, map[string]any{"child_id": string(rune('c' + index)), "status": "running"})
	}
	if len(state.Activity.Helpers) > helperActivityLimit {
		t.Fatalf("helpers grew to %d", len(state.Activity.Helpers))
	}
}
