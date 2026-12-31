package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/cron"
	"harness/internal/events"
)

func TestRemovalPreviewListsAgentDependencies793(t *testing.T) {
	s, _, _ := twoAgents(t)
	beta, err := s.registry.Create("Beta inbox", "beta", "")
	if err != nil {
		t.Fatal(err)
	}
	preview := func() agentRemoval {
		t.Helper()
		response := postConsole(t, s, "/api/agents", `{"action":"delete-preview","id":"beta"}`)
		var data agentRemoval
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &data) != nil {
			t.Fatalf("preview HTTP %d: %s", response.Code, response.Body)
		}
		return data
	}
	empty := preview()
	if len(empty.Dependencies) != 0 || len(empty.Running) != 0 {
		t.Fatalf("empty preview: %+v", empty)
	}
	grant := agent.AgentJobGrant("alpha", "Alpha", "beta", "Beta")
	data, err := json.Marshal(map[string]map[string]agent.StandingGrant{s.ConfigSnapshot().Profiles.Active: {grant.ID: grant}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "grants.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	s.runner.Gate().SetStandingGrantStore(path)
	manager := cron.New(t.TempDir(), nil, nil)
	s.SetSchedules(manager)
	if _, err := manager.Apply(t.Context(), cron.Args{Action: "create", Name: "Daily review", Schedule: "every 1h", Prompt: "Review", Owner: &cron.ChatRef{ID: beta.ID, CreatedAt: beta.CreatedAt.UTC().Format(time.RFC3339Nano)}}); err != nil {
		t.Fatal(err)
	}
	s.agentNet.waiting[beta.ID] = []agentLetter{{mail: events.AgentMail{From: "Alpha"}}}
	full := preview()
	want := []string{"Always allow jobs from Alpha to Beta.", "Job waiting from Alpha in Beta inbox.", "Scheduled job Daily review uses this agent's chat."}
	if !slices.Equal(full.Dependencies, want) || full.Token == empty.Token {
		t.Fatalf("preview dependencies %v, token changed %t", full.Dependencies, full.Token != empty.Token)
	}
}
