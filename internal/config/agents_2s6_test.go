package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestAgentBIsTheStableBuiltInAgent(t *testing.T) {
	cfg := Defaults(t.TempDir())
	if got := cfg.DefaultAgentID(); got != "agent_b" {
		t.Fatalf("default agent = %q, want agent_b", got)
	}
	if cfg.Agents[0].Name != "agent_b" {
		t.Fatalf("built-in name = %q", cfg.Agents[0].Name)
	}
}

func TestAgentNewFieldsAndLegacyPromptMigration(t *testing.T) {
	var agent Agent
	if err := json.Unmarshal([]byte(`{"name":"agent_b","b":"local","model":"m2","prompt":"new","private":true}`), &agent); err != nil {
		t.Fatal(err)
	}
	if agent.Model != "m2" || agent.Prompt != "new" || !agent.Private {
		t.Fatalf("new fields not loaded: %#v", agent)
	}
	var legacy Agent
	if err := json.Unmarshal([]byte(`{"name":"Local","b":"local","prompt_addendum":"old"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Prompt != "old" {
		t.Fatalf("legacy prompt = %q", legacy.Prompt)
	}
	var currentWithoutEffort Agent
	if err := json.Unmarshal([]byte(`{"name":"Current","thinking":true,"toolset":["read_file"],"future_key":"ignored"}`), &currentWithoutEffort); err != nil {
		t.Fatal(err)
	}
	if currentWithoutEffort.Effort != "" || !currentWithoutEffort.Thinking || len(currentWithoutEffort.Toolset) != 1 {
		t.Fatalf("an unchanged saved profile changed while loading: %#v", currentWithoutEffort)
	}
}

func TestAgentConnectionSelectsItsModel(t *testing.T) {
	cfg := Defaults(t.TempDir())
	cfg.Connections[0].Models = []ConnectionModel{{Model: "m1"}, {Model: "m2"}}
	cfg.Connections[0].Model = "m1"
	cfg.Agents[0].Model = "m2"
	connection, ok := cfg.AgentConnection("agent_b", "b")
	if !ok || connection.Model != "m2" {
		t.Fatalf("agent connection = %#v, %v", connection, ok)
	}
}

func TestAgentsBecomeProfilesAndConnectionsKeepBehavior2t8(t *testing.T) {
	root := t.TempDir()
	cfg := Defaults(root)
	a := cfg.Connections[0]
	a.ID, a.Label, a.Model = "alpha", "Alpha", "model-a"
	b := a
	b.ID, b.Label, b.Model = "beta", "Beta", "model-b"
	c := a
	c.ID, c.Label, c.AgentProfile = "current", "Current", "current"
	cfg.ConfigVersion = 14
	cfg.Connections = []Connection{a, b, c}
	cfg.Agents = []Agent{
		{Name: "agent_b", B: "alpha", Model: "model-a", Toolset: FullToolset()},
		{Name: "Writer", B: "beta", Model: "model-b", Prompt: "writer prompt", Toolset: []string{"read_file"}, Private: true},
		{Name: "Reviewer", B: "alpha", Prompt: "review prompt", Toolset: []string{"read_file", "search"}},
		{Name: "Current", Toolset: []string{"read_file"}},
		{Name: "Missing", B: "absent", Toolset: []string{"read_file"}},
	}
	path := filepath.Join(root, "harness.json")
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, migrated, _, err := LoadWithTemplate(path, path)
	if err != nil {
		t.Fatal(err)
	}
	if !migrated || loaded.ConfigVersion != CurrentConfigVersion {
		t.Fatalf("migrated=%t version=%d", migrated, loaded.ConfigVersion)
	}
	if len(loaded.Agents) != 5 || loaded.Agents[1].Prompt != "writer prompt" || !loaded.Agents[1].Private || loaded.Agents[1].B != "" || loaded.Agents[1].Model != "" {
		t.Fatalf("profiles changed: %+v", loaded.Agents)
	}
	// item 3bz: each agent's binding becomes its default and its only offered model; the
	// legacy fields are gone, and a binding to a missing model reads "no model"
	for index, want := range []string{"alpha", "beta", "alpha", "current", ""} {
		agent := loaded.Agents[index]
		if agent.B != "" || agent.Model != "" || agent.ModelAssignment == nil || agent.ModelAssignment.ConnectionID != want {
			t.Fatalf("agent %d: legacy binding not carried as its default %q: %+v", index, want, agent)
		}
		if offered := []string{want}; want == "" && len(agent.Models) != 0 || want != "" && !slices.Equal(agent.Models, offered) {
			t.Fatalf("agent %d offered on %v, want only its default", index, agent.Models)
		}
	}
	for _, connection := range loaded.Connections {
		if connection.AgentProfile != "" || connection.Fallback != "" {
			t.Fatalf("legacy connection binding survived: %+v", connection)
		}
	}
	if len(loaded.Connections) != 3 || loaded.Connections[1].Model != "model-b" {
		t.Fatal("model catalog changed during migration")
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	loadedAgain, migratedAgain, _, err := LoadWithTemplate(path, path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if migratedAgain || string(first) != string(second) || len(loadedAgain.Connections) != len(loaded.Connections) {
		t.Fatalf("second load changed migration: migrated=%t", migratedAgain)
	}
}
