package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Item 36j (a): a new install, a model installed here and a model added to a connection keep
// reasoning between turns; (b) a stored connection is read as it was written, whether its
// file says preserve false or was written before preserve existed.
func TestNewConnectionsKeepReasoningAndStoredOnesAreReadAsWritten36j(t *testing.T) {
	if fresh := Defaults(t.TempDir()); !fresh.Connections[0].Reasoning.Preserve || !fresh.Connections[0].Reasoning.Enabled || !fresh.Agents[0].Thinking {
		t.Fatalf("new install: %+v thinking=%t", fresh.Connections[0].Reasoning, fresh.Agents[0].Thinking)
	}
	installed := Config{Connections: []Connection{{ID: "installed-local", BaseURL: "http://127.0.0.1:9", Model: "local"}}}
	ApplyDefaults(&installed)
	if !installed.Connections[0].Reasoning.Preserve || !installed.Connections[0].Reasoning.Enabled {
		t.Fatalf("installed: %+v", installed.Connections[0].Reasoning)
	}
	if model := NewConnectionModel("added", 8192); !model.Reasoning.Preserve {
		t.Fatal("a model added to a connection keeps reasoning")
	}
	for name, stored := range map[string]string{
		"says false":           `{"id":"old","base_url":"http://127.0.0.1:9","model":"m","models":[{"model":"m","reasoning":{"control":"auto","enabled":true,"preserve":false}}]}`,
		"before preserve":      `{"id":"old","base_url":"http://127.0.0.1:9","model":"m","models":[{"model":"m","reasoning":{"control":"auto","enabled":true}}]}`,
		"oldest, no models":    `{"id":"old","base_url":"http://127.0.0.1:9","model":"m"}`,
		"legacy top reasoning": `{"id":"old","base_url":"http://127.0.0.1:9","model":"m","reasoning":{"control":"auto","enabled":true}}`,
	} {
		var connection Connection
		if err := json.Unmarshal([]byte(stored), &connection); err != nil {
			t.Fatal(err)
		}
		if connection.Reasoning.Preserve {
			t.Fatalf("%s: a stored connection was changed", name)
		}
		// the model it already has is not a new one
		connection.SelectModel("m", 0)
		if connection.Reasoning.Preserve {
			t.Fatalf("%s: selecting its own model changed it", name)
		}
		connection.SelectModel("second", 0)
		if !connection.Reasoning.Preserve {
			t.Fatalf("%s: a second model added to it keeps reasoning", name)
		}
	}
}

// Item 36j check 3: a settings file whose connection does not keep reasoning is byte-identical
// after it is loaded and saved again by this release.
func TestASettingsFileWithPreserveOffIsUnchanged36j(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness.json")
	cfg := Defaults(filepath.Dir(path))
	cfg.Connections[0].Model = "m"
	cfg.Connections[0].Reasoning.Preserve = false
	cfg.Connections[0].StoreActiveModel()
	cfg.Connections[0].Reasoning.Enabled = false
	cfg.Connections[0].StoreActiveModel()
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	// a file on his disk has been loaded and saved by the app at least once
	settled, _, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := settled.Save(path); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	loaded, _, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("loading rewrote the file")
	}
	if loaded.Connections[0].Reasoning.Preserve || loaded.Connections[0].Reasoning.Enabled {
		t.Fatalf("loaded: preserve=%t thinking=%t", loaded.Connections[0].Reasoning.Preserve, loaded.Connections[0].Reasoning.Enabled)
	}
	if err := loaded.Save(path); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatalf("saving again changed the file:\n%s\n---\n%s", before, after)
	}
}
