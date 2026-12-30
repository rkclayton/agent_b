package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"harness/internal/config"
	contextmgr "harness/internal/context"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/tools"
)

type resultFixture769 struct {
	recoveryFixtureTool
	data  string
	reads atomic.Int32
}

func (f *resultFixture769) Call(context.Context, *session.Session, map[string]any) (string, error) {
	f.reads.Add(1)
	return f.data, nil
}

func TestFileBatchAfterReply769(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Context.Accounting = "estimated"
	service := &resultFixture769{recoveryFixtureTool: "call_service"}
	const template = `{"assets":[{"name":"a"},{"name":"b"},{"name":"c"},{"name":"cobalt-bird"}],"padding":"%s","last":true}`
	service.data = fmt.Sprintf(template, strings.Repeat("z", 39600-len(template)+2))
	if estimatedTokenCount(service.data) != 11000 {
		t.Fatal("fixture tokens")
	}
	var requests atomic.Int32
	var ref atomic.Value
	ref.Store("")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream   bool
			Messages []llm.Message
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || !req.Stream {
			http.Error(w, "unexpected", 400)
			return
		}
		n := requests.Add(1)
		var body, second string
		for _, m := range req.Messages {
			if m.Role == "tool" && m.ToolCallID == "service" {
				body, _ = m.Content.(string)
			}
			if m.Role == "tool" && m.ToolCallID == "second" {
				second, _ = m.Content.(string)
			}
		}
		switch n {
		case 1:
			recoveryToolCall(t, w, "service", "call_service", map[string]any{"path": "/assets"})
		case 2:
			if !strings.Contains(body, service.data) {
				t.Errorf("first use got %d bytes", len(body))
			}
			recoveryToolCall(t, w, "step", "run_script", map[string]any{"source": "continue"})
		case 3:
			if !strings.Contains(body, service.data) {
				t.Error("result filed before the batch crossed 10%")
			}
			recoveryToolCall(t, w, "second", "call_service", map[string]any{"path": "/more-assets"})
		case 4:
			if !strings.Contains(body, service.data) || !strings.Contains(second, service.data) {
				t.Error("batch filed before the model saw the second result")
			}
			recoveryToolCall(t, w, fmt.Sprintf("step%d", n), "run_script", map[string]any{"source": fmt.Sprint(n)})
		case 5:
			for _, item := range []struct{ body, path string }{{body, "/assets"}, {second, "/more-assets"}} {
				if !strings.Contains(item.body, item.path) || strings.Contains(item.body, "cobalt-bird") || estimatedTokenCount(item.body) >= 60 {
					t.Errorf("bad reference for %s, %d bytes", item.path, len(item.body))
				}
			}
			_, tail, ok := strings.Cut(body, "recall {\"id\":\"")
			if !ok {
				t.Error("no recall id")
			}
			id, _, _ := strings.Cut(tail, "\"")
			ref.Store(id)
			recoveryToolCall(t, w, "lookup", "recall", map[string]any{"id": ref.Load(), "query": "cobalt_bird"})
		default:
			answer := fmt.Sprint(req.Messages[len(req.Messages)-1].Content)
			if !strings.Contains(answer, "assets[3].name = cobalt-bird") || estimatedTokenCount(answer) >= 300 {
				t.Errorf("recall returned %d bytes, %.120s", len(answer), answer)
			}
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": "done"}, "finish_reason": "stop"}}})
		}
	}))
	defer server.Close()
	c := &cfg.Connections[0]
	c.BaseURL, c.Model, c.Context.NCtx = server.URL, "fixture", 131072
	c.Capabilities.Streaming, c.Capabilities.ToolCalls = true, true
	lookup := func(id string) (*config.Connection, bool) { return c, c.ID == id }
	current := func() config.Config { return cfg }
	launch := func() (*session.Registry, *events.Writers, *events.Bus, *tools.Recall) {
		w, err := events.NewWriters(filepath.Join(root, "logs"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { w.Close() })
		bus := events.NewBus()
		bus.SetSink(w.Write)
		reg := session.NewRegistry(bus, w, lookup, 0, current)
		reg.SetProfileRoot(root)
		return reg, w, bus, tools.NewRecall(nil, func() tools.ChatHistoryReader { return w })
	}
	reg, w, bus, recall := launch()
	s, err := reg.Create("Fixture", cfg.DefaultAgentID(), root)
	if err != nil {
		t.Fatal(err)
	}
	s.ToolsEnabled = map[string]bool{"call_service": true, "run_script": true, "recall": true}
	s.Append(events.Message{ID: "task", Role: "user", Content: "Inspect the assets", Category: "history"})
	runner := NewRunner(bus, tools.New(service, recoveryFixtureTool("run_script"), recall), &PromptRenderer{text: "system"}, lookup, current)
	if reason, detail, _ := runner.Run(t.Context(), s, "test"); reason != "done" || requests.Load() != 6 || service.reads.Load() != 2 {
		t.Fatalf("%s %s requests %d calls %d", reason, detail, requests.Load(), service.reads.Load())
	}
	var id string
	for _, m := range s.MessagesCopy() {
		if m.Name == "call_service" && m.ToolCallID == "service" && m.Filed != "" && m.Elided {
			id = m.ID
		}
	}
	if id == "" {
		t.Fatal("no filed tool")
	}
	testRecall := func() {
		d := recall.CallDetailed(t.Context(), s, map[string]any{"id": "call_service:" + id, "query": "cobalt_bird"})
		if d.Err != nil || !d.Untrusted || !strings.Contains(d.Content, "assets[3].name = cobalt-bird") || estimatedTokenCount(d.Content) >= 300 {
			t.Fatalf("recall %v %.120s", d.Err, d.Content)
		}
	}
	testRecall()
	snapshot := s.Snapshot()
	if err := reg.Close(s.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	reg, w, bus, recall = launch()
	s, err = reg.Restore(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err = reg.Reopen(s.ID); err != nil {
		t.Fatal(err)
	}
	testRecall()
	s.Append(events.Message{ID: "later", Role: "user", Category: "history", Content: "Continue", Tokens: 5})
	s.Append(events.Message{ID: "recent", Role: "assistant", Category: "history", Tokens: 3000, Content: strings.Repeat("a", 10800)})
	result := contextmgr.New(bus).Compact(t.Context(), s, "compact", contextmgr.OneRuleInput{Used: 8100, Window: 8192, SummaryPct: .9, Pin: "later", HandOffID: "handoff", Summarize: func([]events.Message, int) (string, error) {
		return "DONE:\nRead assets.\nNEXT:\nContinue.\nFILES CHANGED:\nNone.\nOPEN QUESTIONS:\nNone.\nRULES:", nil
	}})
	if !result.Changed || result.Stop != "" {
		t.Fatal(result)
	}
	testRecall()
}
