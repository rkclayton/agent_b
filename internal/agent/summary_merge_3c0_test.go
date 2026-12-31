package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"harness/internal/config"
	contextmgr "harness/internal/context"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/session"
	"harness/internal/tools"
)

// recallStandIn reads back into the chat's record, as recall reads its journal: what
// compaction took out of the context is still there; the summaries are not the record.
type recallStandIn struct{ record []events.Message }

func (*recallStandIn) Name() string        { return "recall" }
func (*recallStandIn) Description() string { return "read back into this chat" }
func (*recallStandIn) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}}}
}
func (r *recallStandIn) Call(_ context.Context, _ *session.Session, args map[string]any) (string, error) {
	query, _ := args["query"].(string)
	for _, message := range r.record {
		if strings.Contains(message.Content, query) {
			return message.Content, nil
		}
	}
	return "no match", nil
}

type merge3c0 struct {
	mu        sync.Mutex
	summaries int
	inputs    []string // each ordinary compaction's request
	merges    []string // each merge request
	failMerge bool
	cutsLeft  int
	limits    []int
	record    *events.Writers
}

func (m *merge3c0) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, request *http.Request) {
		raw, _ := io.ReadAll(request.Body)
		body := string(raw)
		m.mu.Lock()
		defer m.mu.Unlock()
		if strings.Contains(body, `"stream":true`) {
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}})
			return
		}
		message := map[string]any{"role": "assistant"}
		finish := "stop"
		switch {
		case strings.Contains(body, "Write ONE hand-off"):
			m.merges = append(m.merges, body)
			var limit struct {
				MaxTokens int `json:"max_tokens"`
			}
			_ = json.Unmarshal(raw, &limit)
			m.limits = append(m.limits, limit.MaxTokens)
			if m.failMerge {
				http.Error(w, `{"error":{"message":"merge refused by the stand-in"}}`, http.StatusBadRequest)
				return
			}
			if !strings.Contains(body, `"role":"tool"`) {
				// the planted gap: the summaries name a launch word without giving it
				message["content"] = ""
				message["tool_calls"] = []any{map[string]any{"id": "r1", "type": "function", "function": map[string]any{"name": "recall", "arguments": `{"query":"launch word"}`}}}
			} else {
				fact := "missing"
				if strings.Contains(body, "ZEBRA-41") {
					fact = "the launch word is ZEBRA-41"
				}
				message["content"] = "DONE: merged summaries; " + fact + "\nFILES CHANGED:\nOPEN QUESTIONS:"
				if m.cutsLeft > 0 {
					m.cutsLeft--
					finish = "length"
				}
			}
		case strings.Contains(body, "Write a compact hand-off"):
			m.inputs = append(m.inputs, body)
			m.summaries++
			message["content"] = fmt.Sprintf("DONE: summary %d (the launch word was set in the first message). Decided to keep fixture/path.\nNEXT: BLOCKED on the old server\nFILES CHANGED:\nOPEN QUESTIONS:\nRULES:", m.summaries)
		default:
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": message, "finish_reason": finish}}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 20}})
	}
}

// drive3c0 takes the chat through count compactions, one per run.
func drive3c0(t *testing.T, mergeAfter, count int, failMerge bool) (*merge3c0, *compactions36n, *session.Session) {
	return driveMerge(t, mergeAfter, count, &merge3c0{failMerge: failMerge})
}

func driveMerge(t *testing.T, mergeAfter, count int, model *merge3c0) (*merge3c0, *compactions36n, *session.Session) {
	t.Helper()
	runner, item, closeServer := backstopFixture(t, model.handler(t), func(cfg *config.Config) { cfg.Context.MergeSummariesAfter = mergeAfter })
	t.Cleanup(closeServer)
	if mergeAfter == 0 {
		record, err := events.NewWriters(filepath.Join(t.TempDir(), "logs"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = record.Close() })
		if err := record.Write(events.New(events.SessionCreated, item.ID, "", nil)); err != nil {
			t.Fatal(err)
		}
		model.record = record
		runner.bus.SetSink(record.Write)
	}
	first := events.Message{ID: "u1", Role: "user", Category: "history", Content: "Remember: the launch word is ZEBRA-41. Then work."}
	runner.tools = tools.New(&retryWriteTool{}, &recallStandIn{record: []events.Message{first}})
	item.ToolsEnabled["recall"] = true
	item.ReplaceRunMessages([]events.Message{first})
	connection, _ := runner.connection("main")
	off := 0.0
	connection.Context.CompactWhenDonePct = &off
	usable := float64(connection.Context.NCtx - connection.Context.OutputReserve())
	seen := watch36n(runner)
	for i := range count {
		item.Append(events.Message{ID: fmt.Sprintf("answer-%d", i), Role: "assistant", Category: "history", Content: strings.Repeat("word ", int(.95*usable*3.6/5))})
		item.Append(events.Message{ID: fmt.Sprintf("u-%d", i+2), Role: "user", Category: "history", Content: fmt.Sprintf("task %d", i+2)})
		if reason, detail, _ := runner.Run(context.Background(), item, fmt.Sprintf("r%d", i+1)); reason != "done" {
			t.Fatalf("run %d: %s %s", i+1, reason, detail)
		}
	}
	return model, seen, item
}

func merges3c0(seen *compactions36n) []map[string]any {
	seen.mu.Lock()
	defer seen.mu.Unlock()
	var out []map[string]any
	for _, data := range seen.data {
		if data["kind"] == "merge" {
			out = append(out, data)
		}
	}
	return out
}

func TestTenSummariesBecomeOneWithRecall3c0(t *testing.T) {
	t.Run("the four newest stay whole and recall fills the older gap", func(t *testing.T) {
		model, seen, item := drive3c0(t, 10, 12, false)
		if model.summaries != 12 {
			t.Fatalf("ordinary compactions %d, want 12", model.summaries)
		}
		for i, input := range model.inputs {
			if strings.Contains(input, "DONE: summary") || strings.Contains(input, "DONE: merged") {
				t.Fatalf("compaction %d was sent an earlier summary", i+1)
			}
		}
		merges := merges3c0(seen)
		if len(merges) != 1 {
			t.Fatalf("got %d merges", len(merges))
		}
		for _, m := range merges {
			if m["outcome"] != "merged" || m["merged"] != 6 || m["recalls"] != 1 {
				t.Fatalf("merge %v", m)
			}
		}
		if len(model.merges) != 2 {
			t.Fatalf("merges %v", merges)
		}
		// The six oldest are merged first.
		merge := model.merges[0]
		if !strings.Contains(merge, "summary 1 ") || strings.Index(merge, "summary 1 ") > strings.Index(merge, "summary 6 ") || strings.Contains(merge, "summary 7 ") ||
			!strings.Contains(merge, "Omit NEXT lists") || !strings.Contains(merge, "past blockers") || !strings.Contains(merge, "Preserve decisions, paths") {
			t.Fatal("the merge did not read the summaries oldest first")
		}
		summaries, _ := contextmgr.CarriedSummaries(item.RunMessages())
		if len(summaries) != 7 || !strings.Contains(summaries[6].Content, "ZEBRA-41") || strings.Contains(summaries[6].Content, "NEXT:") {
			t.Fatal("missing recalled fact")
		}
		for i, m := range summaries[:4] {
			if !strings.Contains(m.Content, fmt.Sprintf("summary %d ", 12-i)) {
				t.Fatalf("changed recent summary %d", i)
			}
		}
		if !strings.Contains(summaries[0].Content, "summary 12") {
			t.Fatalf("carried %d summaries: %v", len(summaries), summaries)
		}
	})
	t.Run("a failed merge keeps the summaries and the run goes on", func(t *testing.T) {
		model, seen, item := drive3c0(t, 10, 11, true)
		merges := merges3c0(seen)
		if len(merges) != 2 || merges[0]["outcome"] != "kept" || merges[0]["fallback_reason"] != "error" || len(model.merges) != 2 {
			t.Fatalf("merges %v", merges)
		}
		if summaries, _ := contextmgr.CarriedSummaries(item.RunMessages()); len(summaries) != 11 {
			t.Fatalf("carried %d summaries, want 11", len(summaries))
		}
	})
	t.Run("legacy zero preserves the latest summaries too", func(t *testing.T) {
		model, seen, item := drive3c0(t, 0, 12, false)
		if len(merges3c0(seen)) != 0 || len(model.merges) != 0 {
			t.Fatal("a merge ran with the setting off")
		}
		// Recent hand-offs stay outside the work to be summarized.
		if strings.Contains(model.inputs[1], "DONE: summary 1") || strings.Contains(model.inputs[2], "DONE: summary 2") {
			t.Fatal("an earlier hand-off entered the next summary request")
		}
		if summaries, _ := contextmgr.CarriedSummaries(item.RunMessages()); len(summaries) != 10 || !strings.Contains(summaries[0].Content, "summary 12") {
			t.Fatalf("off, carried %v", summaries)
		}
		cfg := config.Defaults(item.Workspace)
		recall := tools.NewRecall(memory.New(t.TempDir(), func() config.Config { return cfg }, nil), func() tools.ChatHistoryReader { return model.record })
		found, err := recall.Call(t.Context(), item, map[string]any{"query": "summary 1 (the launch word"})
		if err != nil || !strings.Contains(found, "DONE: summary 1 (") {
			t.Fatalf("first summary was not found by recall: %v", err)
		}
	})
	for _, test := range []struct{ cuts, carried int }{{1, 5}, {2, 10}} {
		t.Run(fmt.Sprint("cut answers ", test.cuts), func(t *testing.T) {
			model, seen, item := driveMerge(t, 1, 10, &merge3c0{cutsLeft: test.cuts})
			if len(model.limits) != 3 || model.limits[2] != 2*model.limits[1] || len(merges3c0(seen)) != 1 {
				t.Fatalf("merge limits %v", model.limits)
			}
			if got, _ := contextmgr.CarriedSummaries(item.RunMessages()); len(got) != test.carried {
				t.Fatalf("carried %d summaries, want %d", len(got), test.carried)
			}
		})
	}
}
