package profiles

import (
	"harness/internal/config"
	"path/filepath"
	"testing"
)

func TestProfileAgentOwnersMigrateOnceAndStayProfileScoped367(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "harness.json")
	cfg := config.Defaults(t.TempDir())
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "Alpha", Private: true})
	names := []string{"First", "Second"}
	cfg.Profiles = config.ProfileCatalog{Active: names[0], Names: names[:1]}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	seed := Manager{cfg: &cfg, dataRoot: root}
	if err := seed.writeSettings(Settings{Name: names[0], Agents: cloneAgents(cfg.Agents), Deliver: cfg.Deliver, Notifications: cfg.Notifications}); err != nil {
		t.Fatal(err)
	}
	first, _, err := Open(root, path, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	original := cfg.Agents[1].OwnerID
	if !config.ValidAgentOwnerID(original) {
		t.Fatal("missing persisted owner")
	}
	if err := first.Create(names[1]); err != nil {
		t.Fatal(err)
	}
	if err := first.Switch(names[1]); err != nil {
		t.Fatal(err)
	}
	if !config.ValidAgentOwnerID(cfg.Agents[1].OwnerID) || cfg.Agents[1].OwnerID == original {
		t.Fatal("profile inherited another owner's identity")
	}
	if err := first.Switch(names[0]); err != nil {
		t.Fatal(err)
	}
	reopened, _, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = Open(root, path, reopened); err != nil {
		t.Fatal(err)
	}
	if reopened.Agents[1].OwnerID != original {
		t.Fatal("profile reopen replaced migrated identity")
	}
}
