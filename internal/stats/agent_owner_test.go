package stats

import (
	"os"
	"path/filepath"
	"testing"

	"harness/internal/config"
)

func TestStatisticsKeepAmbiguousLegacyAndDistinguishOwners367(t *testing.T) {
	root := t.TempDir()
	original := config.NewAgentOwnerID()
	replacement := config.NewAgentOwnerID()
	manager := Manager{dir: root, ledgers: map[string]*Ledger{}}
	legacy := []byte(`{"agent_id":"alpha","agent":{"runs":90}}`)
	legacyPath := filepath.Join(root, "alpha.json")
	if err := os.WriteFile(legacyPath, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	first := manager.load(original)
	first.Agent.Runs = 4
	if err := manager.save(first); err != nil {
		t.Fatal(err)
	}
	manager.ledgers = map[string]*Ledger{}
	if got := manager.Snapshot(original); got.Agent.Runs != 4 {
		t.Fatal("reopen lost proven ledger")
	}
	if got := manager.Snapshot(replacement); got.Agent.Runs != 0 {
		t.Fatal("replacement inherited statistics")
	}
	if err := manager.Clear(replacement); err != nil {
		t.Fatal(err)
	}
	if err := manager.Delete(replacement); err != nil {
		t.Fatal(err)
	}
	if got := manager.Snapshot(original); got.Agent.Runs != 4 {
		t.Fatal("deletion affected another owner")
	}
	if err := manager.Delete("alpha"); err == nil {
		t.Fatal("legacy name accepted as owner")
	}
	if b, err := os.ReadFile(legacyPath); err != nil || string(b) != string(legacy) {
		t.Fatalf("legacy ledger changed: %v", err)
	}
}
