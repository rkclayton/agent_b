package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Item 3cz: a file that still carries the retired signing block loads, and the next save drops it.
func TestAConfigWithARetiredSigningBlockLoadsAndDropsIt3cz(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness.json")
	raw, err := json.Marshal(Defaults(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	_ = json.Unmarshal(raw, &file)
	file["signing"] = map[string]any{"thumbprint": "00112233445566778899AABBCCDDEEFF00112233", "timestamp_url": "not a url"}
	raw, _ = json.Marshal(file)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveMachine(*cfg, Overlay{}, Overlay{}, path); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var after map[string]any
	if err := json.Unmarshal(saved, &after); err != nil || after["listen"] == nil {
		t.Fatalf("saved file: %v", err)
	}
	if _, kept := after["signing"]; kept {
		t.Fatal("the retired block was written back")
	}
}
