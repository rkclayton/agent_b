package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// (v): the default is 4000 in code and in the template; a settings file still at the
// retired template value 1500 is lifted once at start, and a value saved by hand is kept.
func TestMemoryBudgetLiftedFromTheTemplateValue35h(t *testing.T) {
	if got := Defaults(t.TempDir()).Memory.MaxTokens; got != 4000 {
		t.Fatalf("code default %d", got)
	}
	template, err := os.ReadFile(filepath.Join("..", "..", "harness.example.json"))
	if err != nil || !strings.Contains(string(template), `"max_tokens": 4000`) {
		t.Fatalf("template default: %v", err)
	}
	load := func(t *testing.T, memory string, marker bool) (*Config, bool, map[string]any) {
		t.Helper()
		dir := t.TempDir()
		var raw map[string]any
		if err := json.Unmarshal(template, &raw); err != nil {
			t.Fatal(err)
		}
		var value any
		_ = json.Unmarshal([]byte(memory), &value)
		raw["memory"] = value
		if marker {
			raw["memory_limit_saved"] = true
		}
		data, _ := json.Marshal(raw)
		path := filepath.Join(dir, "harness.json")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, migrated, _, err := LoadWithRoots(path, filepath.Join("..", "..", "harness.example.json"), dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := cfg.Save(path); err != nil {
			t.Fatal(err)
		}
		saved, _ := os.ReadFile(path)
		var after map[string]any
		_ = json.Unmarshal(saved, &after)
		return cfg, migrated, after
	}
	cfg, migrated, after := load(t, `{"enabled":true,"dir":"memory","max_tokens":1500}`, false)
	if cfg.Memory.MaxTokens != 4000 || !migrated || after["memory_limit_saved"] != nil {
		t.Fatalf("template value: %d migrated=%v marker=%v", cfg.Memory.MaxTokens, migrated, after["memory_limit_saved"])
	}
	cfg, _, after = load(t, `{"enabled":true,"dir":"memory","max_tokens":1500}`, true)
	if cfg.Memory.MaxTokens != 1500 || after["memory_limit_saved"] != true {
		t.Fatalf("a hand-saved 1500 was lifted: %d", cfg.Memory.MaxTokens)
	}
	if cfg, _, _ = load(t, `{"enabled":true,"dir":"memory","max_tokens":2000}`, false); cfg.Memory.MaxTokens != 2000 {
		t.Fatalf("a hand-set 2000 was changed: %d", cfg.Memory.MaxTokens)
	}
}
