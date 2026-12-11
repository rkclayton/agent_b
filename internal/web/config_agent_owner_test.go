package web

import (
	"encoding/json"
	"net/http"
	"testing"

	"harness/internal/config"
)

// The general settings endpoint receives the whole agent catalog during setup.
func TestConfigPatchAssignsOwnerAndRejectsReassignment367(t *testing.T) {
	s, _, writers, _, cfg, _ := consoleServer(t)
	defer writers.Close()
	submit := func(agents []config.Agent, status int) {
		t.Helper()
		b, err := json.Marshal(map[string]any{"agents": agents})
		if err != nil {
			t.Fatal(err)
		}
		response := postConsole(t, s, "/api/config", string(b))
		if response.Code != status {
			t.Fatalf("config response %d: %s", response.Code, response.Body.String())
		}
	}
	first := cfg.Agents[0].OwnerID
	original := cfg.Agents[0]
	original.OwnerID = ""
	submit([]config.Agent{original, {Name: "Beta"}}, http.StatusOK)
	second := cfg.Agents[1].OwnerID
	if first != cfg.Agents[0].OwnerID || !config.ValidAgentOwnerID(second) || second == first {
		t.Fatal("server did not retain and allocate the two owners")
	}
	changed := append([]config.Agent(nil), cfg.Agents...)
	changed[1].OwnerID = config.NewAgentOwnerID()
	submit(changed, http.StatusBadRequest)
	changed[1].OwnerID = first
	submit(changed, http.StatusBadRequest)
	changed[1].Name = "New name"
	submit(changed, http.StatusBadRequest)
	submit(changed[:1], http.StatusBadRequest)
	if len(cfg.Agents) != 2 || cfg.Agents[0].OwnerID != first || cfg.Agents[1].OwnerID != second {
		t.Fatal("rejected patch altered identity")
	}
}
