package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestFullToolPrefixCache846(t *testing.T) {
	r := &Runner{cfg: func() config.Config { return config.Config{} }}
	x := runState{r: r, connection: &config.Connection{}, requestEvent: events.Event{Data: map[string]any{}}}
	for i := 0; i < 25; i++ {
		name := fmt.Sprintf("fixture%d", i)
		x.toolNames = append(x.toolNames, name)
		x.request.Tools = append(x.request.Tools, map[string]any{"function": map[string]any{"name": name, "description": strings.Repeat("x", 2048)}})
	}
	x.request.Messages = []llm.Message{{Role: "user", Content: strings.Repeat("abcd ", 150000)}}
	for i := 0; i < 2*len(r.prefixes); i++ {
		x.s = &session.Session{ID: fmt.Sprint(i)}
		x.recordPromptPrefix()
	}
	var samples, entries int
	for _, prefix := range r.prefixes {
		samples += cap(prefix.sample)
		entries += cap(prefix.tools)
	}
	t.Logf("slots %d, sample bytes %d, tool signatures %d", len(r.prefixes), samples, entries)
	if samples != 1<<20 || entries != 25*len(r.prefixes) {
		t.Fatal("unexpected retention")
	}
}

type wideTool struct{ runPinTool }

func (wideTool) Description() string { return strings.Repeat("schema ", 5000) }

func TestHelperKeepsPreviousRequest846(t *testing.T) {
	rig := newCacheRig(t, 190000)
	delegate := tools.NewDelegate()
	rig.runner.tools = tools.New(delegate, wideTool{"list_dir"})
	delegate.SetHelperTools(rig.runner.describeHelperTools)
	delegate.SetRunner(func(context.Context, *session.Session, tools.DelegateRequest) (tools.DelegateResult, error) {
		return tools.DelegateResult{Outcome: tools.DelegateDone, Summary: "fixture helper result"}, nil
	})
	rig.item.ToolsEnabled = map[string]bool{"delegate": true, "list_dir": true}
	rig.failures = []map[string]any{
		{"name": "delegate", "arguments": `{"task":"Inspect the fixture"}`},
		{"name": "delegate", "arguments": `{"action":"wait","ref":"all"}`},
		{"name": "list_dir", "arguments": "{}"},
	}
	rig.run("Check the fixture.", "r1", false)
	if len(rig.bodies) < 4 || !rig.sent("fixture helper result") {
		t.Fatal("missing helper delivery")
	}
	for i, body := range rig.toolBodies {
		if !bytes.Equal(body, rig.toolBodies[0]) {
			t.Fatalf("request %d changed tools", i+1)
		}
		var entries []struct {
			Function struct{ Name, Description string }
		}
		if err := json.Unmarshal(body, &entries); err != nil {
			t.Fatal(err)
		}
		t.Logf("%d tools %d bytes, %s", i+1, len(body), entries[0].Function.Description)
	}
	report, changed := rig.report()
	if len(changed) > 0 {
		t.Errorf("%s %v", report, rig.prefixes)
	}
}

func TestTaskContinuationAndChangedTool846(t *testing.T) {
	r := newCacheRig(t, 190000)
	x := runState{r: r.runner, s: r.item, connection: &config.Connection{}}
	records := []events.Message{{Role: "user", Content: "fixture"}, {Role: "assistant", Content: "progress"}, {Role: "harness", Category: "task_nudge", Content: "remaining"}}
	offer := func(desc string) map[string]any {
		var messages []llm.Message
		for _, m := range records {
			messages = append(messages, llm.Message{Role: m.Role, Content: m.Content})
		}
		x.request.Messages, _, _ = prepareRequestHistory(messages, records)
		x.request.Tools = []any{map[string]any{"function": map[string]any{"name": "list_dir", "description": strings.Repeat("a", promptPrefixSample) + desc}}}
		x.toolNames = []string{"list_dir"}
		data := map[string]any{}
		x.requestEvent = events.New(events.ModelRequest, "test", "r", data)
		x.recordPromptPrefix()
		return data
	}
	offer("one")
	records = append(records, events.Message{Role: "assistant", Content: "done"})
	if data := offer("one"); data["prompt_prefix"] != "Previous prompt inputs matched" {
		t.Error(data)
	}
	if data := offer("two"); data["prompt_prefix"] != "Offered tools changed" || data["prompt_prefix_tool"] != "list_dir" {
		t.Error(data)
	}
}

func TestDisabledToolAbsentFromNextRequest846(t *testing.T) {
	rig := newCacheRig(t, 32768)
	rig.failures = []map[string]any{{"name": "list_dir", "arguments": "{}"}}
	rig.runner.tools = tools.New(disableFixture{"list_dir"})
	rig.item.ToolsEnabled = map[string]bool{"list_dir": true}
	rig.run("Run the fixture.", "r", false)
	if len(rig.toolBodies) != 2 || !bytes.Contains(rig.toolBodies[0], []byte("list_dir")) || bytes.Contains(rig.toolBodies[1], []byte("list_dir")) {
		t.Fatal("disabled tool did not disappear")
	}
}

type disableFixture struct{ runPinTool }

func (disableFixture) Call(_ context.Context, s *session.Session, _ map[string]any) (string, error) {
	s.DisableTools()
	return "done", nil
}
