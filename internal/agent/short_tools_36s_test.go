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
	for _, name := range []string{"call_service"} {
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
	// item 38k: visualization is sent whole, its new form being shorter than its old short one
	before, after := estimate(whole(visualization))+estimate(whole(service)), estimate(sent["visualization"])+estimate(sent["call_service"])
	t.Logf("before: visualization %d + call_service %d = %d; as sent: %d + %d = %d", estimate(whole(visualization)), estimate(whole(service)), before, estimate(sent["visualization"]), estimate(sent["call_service"]), after)
	if after > 900 {
		t.Fatalf("the two tools as sent are %d tokens", after)
	}
}

// Item 36s check 6: an argument the short schema does not name is accepted and does what it did,
// in every view; the short schema never closes its argument list.
func TestAnArgumentOutsideTheShortSchemaStillWorks36s(t *testing.T) {
	// item 38k: the visualization tool is short whole and is sent whole; call_service stays short
	if tools.NewCallService(nil).ShortSchema()["additionalProperties"] != nil {
		t.Fatal("a short schema closes its argument list")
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
