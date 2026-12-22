package recorder

import (
	"encoding/json"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/telemetry"
)

func TestAppSpeedHoldsEachWaitOnce3cd(t *testing.T) {
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	app := NewApp(now)
	app.now = func() time.Time { return now.Add(2350 * time.Millisecond) }
	app.NoteUsable()
	app.NoteUsable()
	app.NoteSpeed("chat_open_ms."+HistorySize(54<<20), 1900)
	app.NoteSpeed("chat_open_ms."+HistorySize(20<<20), 700)
	app.NoteSpeed("chat_open_ms."+HistorySize(1), 180)
	app.NoteSpeed("chat_switch_ms", 60)
	app.NoteSpeed("chat_switch_ms", 700_000)
	app.Observe(events.New(events.NavigationMeasured, "", "", map[string]any{"to": "settings", "end_to_end_ms": 210.0}))
	app.Observe(events.New(events.NavigationMeasured, "", "", map[string]any{"to": "chat", "end_to_end_ms": 90.0}))
	for range 2000 {
		app.NoteSpeed("full", 1)
	}
	if len(app.speed["full"]) != 512 {
		t.Fatalf("%d waits kept", len(app.speed["full"]))
	}
	delete(app.speed, "full")
	read := func() map[string]any {
		for _, item := range app.Flush() {
			if item.kind == events.AppSpeed {
				raw, _ := json.Marshal(item.data)
				var out map[string]any
				_ = json.Unmarshal(raw, &out)
				t.Logf("app.speed %s", raw)
				return out
			}
			if _, leaked := item.data["usable_ms"]; leaked {
				t.Fatal("app.start carries a field the intake has not admitted")
			}
		}
		t.Fatal("no app.speed")
		return nil
	}
	got := read()
	open, _ := got["chat_open_ms"].(map[string]any)
	one := func(value any) float64 { return value.(map[string]any)["max"].(float64) }
	if got["start_ms"] != 2350.0 || len(open) != 3 || one(open["over_20mb"]) != 1900 || one(open["5_to_20mb"]) != 700 || one(open["under_5mb"]) != 180 ||
		one(got["chat_switch_ms"]) != 60 || one(got["settings_open_ms"]) != 210 || got["memory_mb"].(float64) <= 0 {
		t.Fatalf("app.speed %v", got)
	}
	if second := read(); len(second) != 1 {
		t.Fatalf("the next hour repeats a wait: %v", second)
	}
	late := NewApp(now)
	late.start["listen_ms"], late.start["window_ms"] = int64(900), int64(300_000)
	late.now = func() time.Time { return now.Add(301 * time.Second) }
	late.NoteUsable()
	if late.speed["start_ms"] != nil {
		t.Fatal("a window opened by hand later was counted as a slow start")
	}
}

func TestEveryStopReasonHasOneEndClass3cd(t *testing.T) {
	want := map[string]string{"done": "finished", "reply_empty_reasoning_shown": "finished", "aborted_mid_model": "stopped_by_person",
		"aborted_mid_tool": "stopped_by_person", "aborted_mid_run": "stopped_by_person", "app_closed": "app_closed", "app_ended": "app_closed", "cron_shutdown": "app_closed"}
	for _, reason := range events.StopReasons {
		expected := want[reason]
		if expected == "" {
			expected = "failed"
		}
		if got := telemetry.RunEnd(reason); got != expected {
			t.Errorf("%s ends as %s, want %s", reason, got, expected)
		}
	}
	class, _ := telemetry.Classify(events.RunStopped)
	if _, sent := telemetry.Pick(class, map[string]any{"reason": "done", "end": "finished"})["end"]; sent {
		t.Fatal("end leaves before the intake admits it")
	}
}
