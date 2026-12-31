package web

import (
	"context"
	"strings"
	"testing"

	"harness/internal/config"
)

func TestRenamedAgentStillReceivesMail794(t *testing.T) {
	s, sender, _ := twoAgents(t)
	s.cfg.AgentNetwork.Incoming = config.AgentJobsRun
	response := postConsole(t, s, "/api/agents", `{"action":"update","id":"beta","name":"Renamed Beta"}`)
	if response.Code != 200 {
		t.Fatalf("rename HTTP %d: %s", response.Code, response.Body)
	}
	answer, err := s.talkToAgent(context.Background(), sender, "Beta", "fixture", nil)
	if err != nil || !strings.Contains(answer, "Sent to Renamed Beta.") {
		t.Fatalf("old name: %q, %v", answer, err)
	}
	eventually(t, "reply to message using the old name", func() bool {
		for _, message := range sender.MessagesCopy() {
			if message.AgentMail != nil && message.AgentMail.From == "Renamed Beta" && message.AgentMail.Reply {
				return true
			}
		}
		return false
	})
	response = postConsole(t, s, "/api/agents", `{"action":"duplicate","source_id":"beta","name":"Beta"}`)
	if response.Code != 200 {
		t.Fatalf("duplicate HTTP %d: %s", response.Code, response.Body)
	}
	answer, err = s.talkToAgent(context.Background(), sender, "Beta", "ambiguous fixture", nil)
	if answer != "" || err == nil || !strings.Contains(err.Error(), "Beta, Renamed Beta") {
		t.Fatalf("ambiguous name: %q, %v", answer, err)
	}
}
