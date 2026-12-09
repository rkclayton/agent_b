package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

// toolResults are the chat's tool results for one tool, oldest first.
func toolResults(item *session.Session, name string) []events.Message {
	var out []events.Message
	for _, message := range item.MessagesCopy() {
		if message.Role == "tool" && message.Name == name {
			out = append(out, message)
		}
	}
	return out
}

// Item 36s checks 5: the first call of a tool sent short carries its whole reference, the second
// does not, and after a compaction removed it the next call does again. The calls here are
// refused (no such result, no such service): the reference comes whatever the call did.
func TestAToolSentShortGetsItsReferenceWithItsFirstUse36s(t *testing.T) {
	for _, name := range []string{"visualization", "call_service"} {
		t.Run(name, func(t *testing.T) {
			rig := newCacheRig(t, 32768)
			call := map[string]any{"name": "visualization", "arguments": `{"view":"bar","result_id":"missing-result","label":"day","value":"n"}`}
			if name == "call_service" {
				call = map[string]any{"name": "call_service", "arguments": `{"service":"absent","method":"GET","path":"x"}`}
			}
			rig.failures = []map[string]any{call, call}
			rig.run("draw it", "r1", false)
			results := toolResults(rig.item, name)
			if len(results) != 2 {
				t.Fatalf("%d results", len(results))
			}
			marker := tools.ReferenceMarker(name)
			if !strings.Contains(results[0].Content, marker) || strings.Contains(results[1].Content, marker) {
				t.Fatalf("first has reference %v, second %v", strings.Contains(results[0].Content, marker), strings.Contains(results[1].Content, marker))
			}
			// the whole reference is every argument and its description, as sent before 36s
			var whole map[string]any
			if name == "visualization" {
				whole = tools.NewVisualization(nil).Schema()
			} else {
				whole = tools.NewCallService(nil).Schema()
			}
			full, _ := json.Marshal(whole)
			if !strings.Contains(results[0].Content, string(full)) {
				t.Fatalf("the reference is not the whole schema")
			}
			// a compaction that removed it: the result is stubbed
			messages := rig.item.MessagesCopy()
			for index := range messages {
				if messages[index].Role == "tool" && strings.Contains(messages[index].Content, marker) {
					messages[index].Content, messages[index].Elided = "[result elided by compaction]", true
				}
			}
			rig.item.ReplaceMessages(messages)
			rig.failures = []map[string]any{call}
			rig.run("again", "r2", false)
			results = toolResults(rig.item, name)
			if last := results[len(results)-1]; !strings.Contains(last.Content, marker) {
				t.Fatalf("after the compaction the next call has no reference: %.200s", last.Content)
			}
		})
	}
}

// Item 36s check 4: the two tools as sent, by the product's own estimate (budget.go: a schema's
// characters times 1.1 over 3.6 characters a token), against the whole form sent before.
func TestTheTwoToolsAsSentFitNineHundredTokens36s(t *testing.T) {
	visualization, service := tools.NewVisualization(nil), tools.NewCallService(nil)
	registry := tools.New(visualization, service)
	estimate := func(value any) int {
		data, _ := json.Marshal(value)
		return estimateChars(float64(len([]rune(string(data))))*1.1, 3.6)
	}
	sent := registry.AllSchemas(32768)
	whole := func(tool tools.Tool) any {
		return map[string]any{"type": "function", "function": map[string]any{"name": tool.Name(), "description": tool.Description() + " Effects: " + registry.Effect(tool.Name(), nil), "parameters": tool.Schema()}}
	}
	before, after := estimate(whole(visualization))+estimate(whole(service)), estimate(sent["visualization"])+estimate(sent["call_service"])
	t.Logf("before: visualization %d + call_service %d = %d; as sent: %d + %d = %d", estimate(whole(visualization)), estimate(whole(service)), before, estimate(sent["visualization"]), estimate(sent["call_service"]), after)
	if after > 900 {
		t.Fatalf("the two tools as sent are %d tokens", after)
	}
}

// Item 36s check 6: an argument the short schema does not name is accepted and does what it did,
// in every view; the short schema never closes its argument list.
func TestAnArgumentOutsideTheShortSchemaStillWorks36s(t *testing.T) {
	results := map[string]string{
		"then": `{"status":200,"body":[{"id":"a","visits":9},{"id":"b","visits":4}]}`,
		"now":  `{"status":200,"body":[{"id":"a","visits":12},{"id":"b","visits":4}]}`,
	}
	visualization := tools.NewVisualization(func(_ *session.Session, key string) (string, bool) { value, ok := results[key]; return value, ok })
	if visualization.ShortSchema()["additionalProperties"] != nil || tools.NewCallService(nil).ShortSchema()["additionalProperties"] != nil {
		t.Fatal("a short schema closes its argument list")
	}
	rows := []any{
		map[string]any{"day": "2026-12-01", "visits": 9, "other": 3, "when": "2026-12-01T10:00:00Z", "what": "first", "id": "a"},
		map[string]any{"day": "2026-12-02", "visits": 12, "other": 4, "when": "2026-12-02T10:00:00Z", "what": "second", "id": "b"},
	}
	short, _ := visualization.ShortSchema()["properties"].(map[string]any)
	for _, args := range []map[string]any{
		{"view": "table", "fields": []any{"day", "visits"}, "column_labels": map[string]any{"visits": "Visits per day"}},
		{"view": "bar", "label": "day", "value": "visits", "column_labels": map[string]any{"visits": "Visits per day"}},
		{"view": "line", "label": "day", "value": "visits", "column_labels": map[string]any{"visits": "Visits per day"}},
		{"view": "timeline", "label": "when", "event": "what", "timezone": "UTC"},
		{"view": "comparison", "label": "day", "value": "visits", "column_labels": map[string]any{"visits": "Visits per day"}},
		{"view": "grouped", "label": "day", "item_noun": "visits"},
		{"view": "summary", "fields": []any{"visits"}, "column_labels": map[string]any{"visits": "Visits per day"}},
		{"view": "pie", "label": "day", "value": "visits", "column_labels": map[string]any{"visits": "Visits per day"}},
		{"view": "before_after", "result_id": "now", "baseline_result_id": "then", "key": "id", "fields": []any{"visits"}, "before_label": "Monday", "after_label": "Tuesday"},
	} {
		if args["view"] != "before_after" {
			args["sample_rows"] = rows
		}
		args["title"] = "Visits"
		outside := ""
		for key := range args {
			if _, named := short[key]; !named {
				outside = key
			}
		}
		if outside == "" {
			t.Fatalf("%s: the call uses no argument outside the short schema", args["view"])
		}
		result := visualization.CallDetailed(t.Context(), &session.Session{ID: "main"}, args)
		if result.Err != nil {
			t.Errorf("%s with %s: %v", args["view"], outside, result.Err)
			continue
		}
		drawn, _ := json.Marshal(result.Metadata)
		if labels, ok := args["column_labels"]; ok && args["view"] != "summary" && !strings.Contains(result.Content+string(drawn), labels.(map[string]any)["visits"].(string)) {
			t.Errorf("%s: column_labels was not applied", args["view"])
		}
	}
	// every kind of call_service call, each with an argument outside the short schema, reaches
	// the tool's own checks (an unknown service), never a refusal of the argument
	service := tools.NewCallService(nil)
	callShort, _ := service.ShortSchema()["properties"].(map[string]any)
	for _, args := range []map[string]any{
		{"service": "absent", "method": "GET", "path": "x", "headers": map[string]any{"Accept": "application/json"}, "limit": 100},
		{"service": "absent", "operation": "listItems", "params": map[string]any{}, "accept": "application/json"},
		{"service": "absent", "list": true, "offset": 1},
		{"service": "absent", "tool": "t", "arguments": map[string]any{}, "limit": 10},
		{"service": "absent", "reads": map[string]any{"path": "items/{id}", "ids": []any{"1"}, "concurrency": 2}},
		{"service": "absent", "aggregate": map[string]any{"result_id": "r", "rows": "body.items[]", "group_by": []any{"x"}}},
	} {
		outside := ""
		for key := range args {
			if _, named := callShort[key]; !named {
				outside = key
			}
		}
		for _, key := range []string{"reads", "aggregate"} { // their inner fields are in the reference only
			if _, ok := args[key]; ok {
				outside = key + " fields"
			}
		}
		if outside == "" {
			t.Fatalf("%v uses no argument outside the short schema", args)
		}
		result := service.CallDetailed(t.Context(), &session.Session{ID: "main"}, args)
		text := result.Content
		if result.Err != nil {
			text += result.Err.Error()
		}
		if strings.Contains(strings.ToLower(text), "unknown argument") || strings.Contains(strings.ToLower(text), "not allowed") && strings.Contains(text, outside) {
			t.Errorf("%v: refused for %s: %s", args, outside, text)
		}
	}
}

// Item 36s check 2: a new connection's reserve is one eighth of its window, capped as before.
func TestANewConnectionReservesOneEighth36s(t *testing.T) {
	for window, want := range map[int]int{8192: 1024, 16384: 2048, 32768: 4096, 65536: 8192, 262144: 32768} {
		model := config.NewConnectionModel("m", window)
		if model.Context.ReserveOutput != want || model.Context.OutputReserve() != want {
			t.Errorf("%d: reserve %d / %d, want %d", window, model.Context.ReserveOutput, model.Context.OutputReserve(), want)
		}
	}
}
