package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/tools"
)

func TestBrokenHandOffLeavesWork759(t *testing.T) {
	for _, issue := range []string{"null", "empty", "error", "tool_call", "cut", "headings", "retry"} {
		t.Run(issue, func(t *testing.T) {
			calls := 0
			const whole = "DONE: stable\nNEXT: review\nFILES CHANGED: none\nOPEN QUESTIONS: none"
			var sizes []int
			runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, req *http.Request) {
				var input struct {
					Max      int `json:"max_tokens"`
					Messages []struct{ Content string }
				}
				if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
					t.Error(err)
				}
				calls++
				sizes = append(sizes, input.Max)
				if len(input.Messages) < 2 || !strings.Contains(input.Messages[0].Content, "project instructions") || !strings.Contains(input.Messages[0].Content, "current request") {
					t.Error("missing task context")
				}
				msg := map[string]any{"role": "assistant", "content": whole}
				finish := "stop"
				switch issue {
				case "null":
					msg["content"] = nil
				case "empty":
					msg["content"] = ""
				case "error":
					http.Error(w, "fixture", 400)
					return
				case "tool_call":
					msg["tool_calls"] = []map[string]any{{"id": "bad", "type": "function", "function": map[string]string{"name": "read_file", "arguments": "{}"}}}
				case "cut":
					finish = "length"
				case "headings":
					msg["content"] = "DONE: partial"
				case "retry":
					if calls == 1 {
						msg["content"] = nil
					} else {
						msg["content"] = whole + "\nRULES:"
					}
				}
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": finish}}})
			}, func(*config.Config) {})
			defer closeServer()
			seen := watch36n(runner)
			item.ProjectBlock = "project instructions"
			item.ReplaceRunMessages([]events.Message{
				{ID: "old", Role: "harness", Category: "summary", Content: whole, Tokens: 25},
				{ID: "work", Role: "assistant", Content: "pending work", Tokens: 10},
				{ID: "task", Role: "user", Content: "current request", Tokens: 5},
			})
			item.SetRunPin("task")
			conn, _ := runner.connection("main")
			x := &runState{r: runner, s: item, ctx: t.Context(), connection: conn, runID: "fixture", budget: events.Budget{Ceiling: 28000}}
			got := x.compactContext(.8, "threshold", 27000, false)
			if calls != 2 || len(sizes) != 2 || sizes[1] != sizes[0]*2 || got.Stop != "" {
				t.Fatalf("%d %v %+v", calls, sizes, got)
			}
			if issue == "retry" && got.HandOffTokens == 0 {
				t.Fatal("valid retry lost")
			}
			if issue != "retry" {
				have := map[string]string{}
				for _, m := range item.RunMessages() {
					have[m.ID] = m.Content
				}
				if have["old"] != whole || have["work"] != "pending work" || have["task"] != "current request" {
					t.Fatalf("lost context %v", have)
				}
				if len(seen.data) != 1 || seen.data[0]["fallback_reason"] != issue {
					t.Fatalf("failure reason %v", seen.data)
				}
			}
		})
	}
}

func TestHelperCompactionRead759(t *testing.T) {
	runner, item, closeServer := backstopFixture(t, nil, func(*config.Config) {})
	defer closeServer()
	item.ParentSessionID = "parent"
	item.ToolsEnabled["read_file"] = true
	runner.tools = tools.New(tools.NewReadFile(config.Defaults(item.Workspace).Tools.ReadFile))
	name := filepath.Join(item.Workspace, "fixture.txt")
	if err := os.WriteFile(name, []byte("local fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	x := runState{s: item, r: runner, ctx: t.Context()}
	if !x.canRefreshCompactionReads() {
		t.Fatal("helper cannot refresh")
	}
	if got, ok := x.refreshCompactionRead(fmt.Sprintf(`{"path":%q}`, name), 200); !ok || !strings.Contains(got, "local fixture") {
		t.Fatal("helper refresh", ok, got)
	}
	item.ToolsEnabled["read_file"] = false
	if x.canRefreshCompactionReads() {
		t.Fatal("disabled read restored")
	}
}

func TestTrimSparesStartingRead759(t *testing.T) {
	runner, item, closeServer := backstopFixture(t, nil, func(*config.Config) {})
	defer closeServer()
	item.SetRunPin("task")
	item.ReplaceRunMessages([]events.Message{
		{ID: "task", Role: "user", Content: "Read the task.", Tokens: 4},
		{ID: "first", Role: "tool", Name: "read_file", Category: "files", Content: strings.Repeat("file", 4000), Tokens: 4000},
		{ID: "last", Role: "tool", Name: "shell", Category: "results", Content: strings.Repeat("log", 1500), Tokens: 1200},
	})
	conn, _ := runner.connection("main")
	x := runState{r: runner, s: item, ctx: t.Context(), connection: conn, runID: "fixture", budget: events.Budget{Ceiling: 6000, UsedEst: 6000}}
	if !x.trimAfterSummary() {
		t.Fatal("no trim")
	}
	got := item.RunMessages()
	if got[1].Elided || len(got[1].Content) != 16000 || !got[2].Elided {
		t.Fatal("wrong result trimmed")
	}
}
