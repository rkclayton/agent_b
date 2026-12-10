package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestRecallReplaysEligibleEvidenceOnSelectedConnection366(t *testing.T) {
	type capture struct{ seen []string }
	endpoint := func(c *capture) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
				http.NotFound(w, r)
				return
			}
			c.seen = append(c.seen, string(data))
			streamReply(t, w, "Received.")
		}))
	}
	var primary, override capture
	a, b := endpoint(&primary), endpoint(&override)
	defer a.Close()
	defer b.Close()
	runner, item, _, cfg := fallbackConnectionFixture(t, a.URL, b.URL, "", 32768)
	root := t.TempDir()
	writers, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	store := chatstore.New(writers.ChatDir())
	writerID := cfg.DefaultAgentID()
	for id, title := range map[string]string{"fixture-source": "Earlier fixture", "fixture-other": "Unrelated fixture"} {
		if _, err := store.Create(id, title, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := writers.Write(events.New(events.SessionCreated, id, "", map[string]any{"session": map[string]string{"agent_id": writerID}})); err != nil {
			t.Fatal(err)
		}
		text := "Nothing relevant."
		if id == "fixture-source" {
			text = "fixture beacon is violet"
		}
		if err := writers.Write(events.New(events.MessageAppended, id, "", events.MessageAppendData{Message: events.Message{ID: "m1", Role: "user", Category: "history", Content: text}})); err != nil {
			t.Fatal(err)
		}
	}
	settings := func() config.Config { return *cfg }
	recall := tools.NewRecall(memory.New(root, settings, nil), func() tools.ChatHistoryReader { return writers })
	recall.SetConfig(settings)
	runner.tools = tools.New(recall)
	item.AgentID = writerID
	run := func(s *session.Session, id string) {
		t.Helper()
		s.Append(events.Message{ID: "u" + id, Role: "user", Category: "history", Content: "Continue."})
		if why, details, _ := runner.Run(t.Context(), s, id); why != "done" {
			t.Fatalf("run %s: %s %s", id, why, details)
		}
	}
	run(item, "r1")
	if len(primary.seen) != 1 || strings.Contains(primary.seen[0], "Earlier fixture") || strings.Contains(primary.seen[0], "Unrelated fixture") {
		t.Fatal("catalog reached initial request")
	}
	detail := recall.CallDetailed(t.Context(), item, map[string]any{"query": "beacon"})
	if detail.Err != nil || !detail.Untrusted {
		t.Fatalf("recall outcome: %+v", detail)
	}
	item.Append(events.Message{ID: "a1", Role: "assistant", Category: "history", ToolCalls: []events.ToolCall{{ID: "c1", Name: "recall", Arguments: `{"query":"beacon"}`}}})
	item.Append(events.Message{ID: "t1", Role: "tool", Category: "results", ToolCallID: "c1", Name: "recall", Content: detail.Content})
	run(item, "r2")
	// Round-trip the retained messages before opening with the chat's override.
	raw, err := json.Marshal(item.MessagesCopy())
	if err != nil {
		t.Fatal(err)
	}
	reopened := &session.Session{ID: item.ID, AgentID: writerID, ConnectionID: "backup", Runnable: true, Workspace: root}
	if err := json.Unmarshal(raw, &reopened.Messages); err != nil {
		t.Fatal(err)
	}
	run(reopened, "r3")
	for _, seen := range [][]string{primary.seen[1:], override.seen} {
		if len(seen) != 1 || !strings.Contains(seen[0], "fixture beacon is violet") || !strings.Contains(seen[0], "Earlier fixture") || strings.Contains(seen[0], "Unrelated fixture") {
			t.Fatal("selected connection received wrong evidence")
		}
	}
}
