package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAgentOwnerMigrationSurvivesRenameRestartAndPartialUpgrade367(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness.json")
	cfg := Defaults(t.TempDir())
	cfg.Agents = append(cfg.Agents, Agent{Name: "Alpha", Private: true})
	firstID := cfg.Agents[0].OwnerID
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, migrated, _, err := Load(path)
	if err != nil || !migrated {
		t.Fatalf("first load: migrated=%t err=%v", migrated, err)
	}
	id := loaded.Agents[1].OwnerID
	if !ValidAgentOwnerID(id) || id == firstID || loaded.Agents[0].OwnerID != firstID {
		t.Fatal("migration replaced a saved identity or reused one")
	}
	loaded.Agents[1].Name = "Beta"
	loaded.Agents = append(loaded.Agents, Agent{Name: "Alpha", OwnerID: NewAgentOwnerID()})
	if err := loaded.Save(path); err != nil {
		t.Fatal(err)
	}
	again, migrated, _, err := Load(path)
	if err != nil || migrated {
		t.Fatalf("reopen: migrated=%t err=%v", migrated, err)
	}
	renamed, ok := again.Agent("alpha")
	replacement, exists := again.Agent(again.Agents[2].StableID())
	if !ok || !exists || renamed.Name != "Beta" || renamed.OwnerID != id || replacement.OwnerID == id {
		t.Fatal("name reuse or reopen changed ownership")
	}
}

func TestAgentOwnerRejectsDuplicateBeforeFillingPartialMigration367(t *testing.T) {
	id := NewAgentOwnerID()
	for _, invalid := range []string{id, "../legacy", AgentID("Alpha")} {
		agents := []Agent{{Name: "Alpha"}, {OwnerID: id, Name: "Beta"}, {OwnerID: invalid, Name: "Gamma"}}
		if changed, err := EnsureAgentOwnerIDs(agents); err == nil || changed || agents[0].OwnerID != "" {
			t.Fatal("invalid ownership partially applied")
		}
	}
}

func TestConfigSaveRetainsOwnerInMemoryAcrossWrites367(t *testing.T) {
	cfg := Defaults(t.TempDir())
	cfg.Agents = append(cfg.Agents, Agent{Name: "Alpha"})
	path := filepath.Join(t.TempDir(), "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	owner := cfg.Agents[1].OwnerID
	if _, ok := cfg.AgentByOwnerID(owner); !ok {
		t.Fatal("saved owner absent from live config")
	}
	if _, ok := cfg.AgentByOwnerID("alpha"); ok {
		t.Fatal("name resolved as proof of ownership")
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, _, _, err := Load(path)
	if err != nil || loaded.Agents[1].OwnerID != owner {
		t.Fatalf("identity changed across saves: %v", err)
	}
}
