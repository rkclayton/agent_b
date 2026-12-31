package web

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"harness/internal/session"
)

func TestPhoneChangesAnOpenChatsAgent804(t *testing.T) {
	f := agentNoticeFixture(t)
	chat, err := f.registry.Create("phone", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	sendAgentNoticeFixture(t, f, chat, "First message.")
	serial := 0
	ask := func(route string, body map[string]string, status int) map[string]string {
		serial++
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reply := dispatch(t, f.server, fmt.Sprintf(`{"v":1,"kind":"request","id":"ask-%d","route":%q,"body":%s}`, serial, route, encoded))
		var got map[string]string
		if reply.Status != status || json.Unmarshal(reply.Body, &got) != nil {
			t.Fatalf("%s got %d %s, want %d", route, reply.Status, reply.Body, status)
		}
		return got
	}
	change := func(id, agent string, status int) map[string]string {
		return ask("chat.agent", map[string]string{"session_id": id, "agent_id": agent}, status)
	}
	for _, tc := range []struct {
		id, agent string
		status    int
		reason    string
	}{
		{"missing", "research", 404, "session not found"},
		{chat.ID, "missing", 400, "agent_id: unknown agent missing"},
	} {
		if got := change(tc.id, tc.agent, tc.status); got["error"] != tc.reason || len(got) != 1 {
			t.Fatal(got)
		}
	}
	ask("chat.agent", map[string]string{"session_id": chat.ID, "agent_id": "review", "permissions": "contained"}, 400)
	if chat.AgentIDCopy() != "coder" {
		t.Fatal("refusal moved the chat")
	}
	got := change(chat.ID, "research", 200)
	if len(got) != 2 || got["agent_id"] != "research" || got["session_id"] != chat.ID || chat.AgentIDCopy() != "research" {
		t.Fatal(got)
	}
	view, _, ok := f.server.openProjectedChat(chat.ID)
	if !ok || !slices.Equal(agentNoticeTranscript(view.Chat), []string{"First message.", "Agent · Coder → Research"}) {
		t.Fatalf("transcript %v", agentNoticeTranscript(view.Chat))
	}
	chat.SetRun(session.RunState{Status: "running", RunID: "r2"})
	pending := change(chat.ID, "review", 202)
	if pending["agent_id"] != "review" || pending["status"] != "pending" || chat.AgentIDCopy() != "research" {
		t.Fatal("in-flight agent changed")
	}
	change(chat.ID, "missing", 400)
	chat.SetRun(session.RunState{Status: "idle"})
	f.server.applyPendingSessionAgents()
	if chat.AgentIDCopy() != "review" {
		t.Fatal("valid pending agent missing at idle")
	}
	chat.SetRun(session.RunState{Status: "starting"})
	if answer := change(chat.ID, "coder", 409); answer["error"] != "session is running" {
		t.Fatal(answer)
	}
	chat.SetRun(session.RunState{Status: "idle"})
	if err := f.registry.Close(chat.ID); err != nil {
		t.Fatal(err)
	}
	if got := change(chat.ID, "coder", 409); got["error"] != "session is closed" || chat.AgentIDCopy() != "review" {
		t.Fatal(got)
	}
}

func TestPhoneAgentDiscovery804(t *testing.T) {
	f := agentNoticeFixture(t)
	chat, err := f.registry.Create("compatibility", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	sendAgentNoticeFixture(t, f, chat, "First message.")
	// A phone without a positive capability never sends the route. This also
	// covers an older PC which accepts the list but ignores unfamiliar words.
	supports := func(body []byte) bool {
		var open struct{ Capabilities []string }
		if err := json.Unmarshal(body, &open); err != nil {
			t.Fatal(err)
		}
		return slices.Contains(open.Capabilities, "chat.agent/1")
	}
	if supports([]byte(`{"session_id":"s1","patches":[],"cursor":{"generation":"g1","offset":19}}`)) {
		t.Fatal("an old answer opted in")
	}
	for i, extra := range []string{"", `,"accepts":["permissions"]`, `,"accepts":["permissions","chat.agent/1"]`} {
		answer := dispatch(t, f.server, fmt.Sprintf(`{"v":1,"kind":"request","id":"open-%d","route":"chat.open","body":{"session_id":%q%s}}`, i, chat.ID, extra))
		if answer.Status != 200 || supports(answer.Body) != (i == 2) || i < 2 && strings.Contains(string(answer.Body), `"chat.agent/1"`) {
			t.Fatalf("capability on case %d status %d", i, answer.Status)
		}
	}
}
