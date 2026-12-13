package recorder

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"harness/internal/events"
	"harness/internal/telemetry"
)

func TestPerformanceKeepsMissingSamplesAndGenuineFastOutput37m(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "model-timing-37m.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Calls   []map[string]any
		Samples map[string][]int
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	record := New()
	publish := func(eventType string, data map[string]any) {
		event := events.New(eventType, "chat", "run", data)
		if eventType == events.ModelResponse {
			timing := events.ModelOutputTiming{FirstTokenMS: -1, FirstVisibleTextMS: -1}
			if sample, ok := nonnegativeMetric(data["first_token_ms"]); ok {
				timing.FirstTokenMS = int64(sample)
			}
			if sample, ok := nonnegativeMetric(data["first_visible_text_ms"]); ok {
				timing.FirstVisibleTextMS = int64(sample)
			}
			event.ModelTiming = &timing
		}
		record.Observe(event)
	}
	publish(events.RunStarted, nil)
	for _, result := range fixture.Calls {
		publish(events.ModelRequest, map[string]any{"turn": result["turn"], "connection_kind": "local"})
		publish(events.ModelDelta, map[string]any{"turn": result["turn"], "kind": "tool_call", "text": ""})
		publish(events.ModelDelta, map[string]any{"turn": 99, "kind": "content", "text": "unrelated"})
		publish(events.ModelResponse, map[string]any{"turn": 99, "first_token_ms": 999, "timings": map[string]any{"predicted_ms": 100}, "usage": map[string]any{"completion_tokens": 10}})
		publish(events.ModelResponse, result)
		publish(events.ModelResponse, result)
	}
	publish(events.ModelRequest, map[string]any{"turn": 5, "connection_kind": "local"})
	publish(events.ModelDelta, map[string]any{"turn": 5, "kind": "content", "text": "failed"})
	active := record.live["chat\x00run"]
	if active.health.calls != 4 || active.firstTTF >= 0 {
		t.Fatalf("completed calls=%d, first completed inference ttft=%d", active.health.calls, active.firstTTF)
	}
	for field, want := range fixture.Samples {
		if got := active.health.samples[field]; !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: got %v want %v", field, got, want)
		}
	}
	perf := active.health.emits(active.summary)[1].data
	class, _ := telemetry.Classify(events.ModelPerf)
	wire := telemetry.Pick(class, perf)
	if number(wire["calls"]) != 4 || wire["first_visible_text_ms"] != nil || wire["prompt_ms"] != nil || wire["prompt_tokens"] != nil {
		t.Fatalf("incorrect reporting coverage or local detail on wire: %v", wire)
	}
	t.Log("4 completed calls; TTFT 2/4 (0 and 12 ms), rate 2/4 (20 and 80 tokens/s), cached count 1/4")
}

func TestGenerationRateRequiresMatchingCountAndDuration37m(t *testing.T) {
	for _, check := range []struct {
		name       string
		timings    map[string]any
		completion int
	}{
		{name: "no generation duration", completion: 50},
		{name: "standalone rate", timings: map[string]any{"predicted_per_second": 100}, completion: 50},
		{name: "zero generation duration", timings: map[string]any{"predicted_ms": 0}, completion: 50},
		{name: "unknown count", timings: map[string]any{"predicted_ms": 300}},
		{name: "explicit zero count", timings: map[string]any{"predicted_ms": 300, "predicted_n": 0}, completion: 50},
		{name: "invalid count", timings: map[string]any{"predicted_ms": 300, "predicted_n": 2.5}, completion: 50},
	} {
		t.Run(check.name, func(t *testing.T) {
			if value, ok := generationRate(check.timings, check.completion); ok {
				t.Fatalf("unavailable rate reported as %d", value)
			}
		})
	}
}
