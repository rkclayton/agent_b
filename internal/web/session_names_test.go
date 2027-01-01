package web

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
)

func TestLiveChatNamesOnOverride(t *testing.T) {
	s, r, w, _, cfg, _ := consoleServer(t)
	defer w.Close()
	cfg.Connections = append(cfg.Connections, runnableTestConnection("other"))
	cfg.Agents[0].Prompt = "Original instructions"
	s.bus.SetSink(nil)
	s.bus.SetDurableSink(w.WriteRecord, s.projector.Apply, s.projector.MarkStale)
	chat, err := r.Create("Weekly report", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.SetChatModel(chat.ID, "other"); err != nil {
		t.Fatal(err)
	}
	chat.SetRun(session.RunState{Status: "running", RunID: "work"})
	before := chat.Snapshot()
	s.bus.Publish(events.New(events.SessionUpdated, chat.ID, "", map[string]any{"notice": "Agent · Starter → Coder", "notice_kind": "switched"}))
	views, patches, cancel, err := s.projector.SubscribeSnapshot(w.SessionCursors())
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	check := func(path, body, agent, label, field string) {
		t.Helper()
		response := postConsole(t, s, path, body)
		if response.Code != 200 {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body)
		}
		got := chat.Snapshot()
		if got.AgentName != agent || got.BConnection != label {
			t.Errorf("live %s / %s, want %s / %s", got.AgentName, got.BConnection, agent, label)
			return
		}
		if got.Run != before.Run || got.ConnectionID != "other" || !got.ModelOverride || got.PromptAddendum != before.PromptAddendum || !reflect.DeepEqual(got.Tools, before.Tools) {
			t.Fatal("rename changed active run")
		}
		current, ok := s.projector.CurrentChat(chat.ID, true)
		if !ok || current.AgentName != agent || current.BConnection != label || !reflect.DeepEqual(current.Chat, views[chat.ID].Chat) {
			t.Fatal("display names or historical rows changed incorrectly")
		}
		timeout := time.After(time.Second)
		for {
			select {
			case p := <-patches:
				for _, op := range p.Operations {
					if op.Path != field {
						continue
					}
					row := phoneChatListPatch(current, p, false)["session"].(map[string]any)
					if row["agent_name"] != agent || row["b_connection"] != label {
						t.Fatal(row)
					}
					return
				}
			case <-timeout:
				t.Fatal("missing rename patch", field)
			}
		}
	}
	check("/api/agents", `{"action":"update","id":"coder","name":"Reviewer"}`, "Reviewer", "other", "/agent_name")
	connections := s.ConfigSnapshot().Connections
	connections[1].Label = "Studio"
	body, err := json.Marshal(map[string]any{"connections": connections})
	if err != nil {
		t.Fatal(err)
	}
	check("/api/config", string(body), "Reviewer", "Studio", "/b_connection")
	reopened := projection.NewStore()
	if _, err = reopened.Snapshot(w.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	view, ok := reopened.CurrentChat(chat.ID, true)
	if !ok || view.AgentName != "Reviewer" || view.BConnection != "Studio" {
		t.Fatalf("journal replay %s / %s", view.AgentName, view.BConnection)
	}
}
