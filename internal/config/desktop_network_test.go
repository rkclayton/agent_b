package config

import (
	"encoding/json"
	"testing"
)

func TestDesktopNetworkSwitchMigrationAndIndependence(t *testing.T) {
	for _, tc := range []struct {
		name, input     string
		agents, desktop bool
	}{
		{"legacy enabled", `{"enabled":true}`, true, true},
		{"legacy disabled", `{}`, false, false},
		{"agents only", `{"enabled":true,"desktop_enabled":false}`, true, false},
		{"desktop only", `{"desktop_enabled":true}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Defaults(t.TempDir())
			if cfg.AgentNetwork.Enabled || cfg.AgentNetwork.DesktopEnabled {
				t.Fatal("new install enabled a network switch")
			}
			if err := ApplyOverlay(&cfg, Overlay{"agent_network": json.RawMessage(tc.input)}); err != nil {
				t.Fatal(err)
			}
			if cfg.AgentNetwork.Enabled != tc.agents || cfg.AgentNetwork.DesktopEnabled != tc.desktop {
				t.Fatalf("network after profile load: %+v", cfg.AgentNetwork)
			}
			cfg.AgentNetwork.Enabled = !tc.agents
			raw, err := json.Marshal(cfg.AgentNetwork)
			if err != nil {
				t.Fatal(err)
			}
			var restored AgentNetwork
			if err := json.Unmarshal(raw, &restored); err != nil {
				t.Fatal(err)
			}
			if restored.Enabled == tc.agents || restored.DesktopEnabled != tc.desktop {
				t.Fatalf("network after toggling agent jobs and reloading: %+v", restored)
			}
		})
	}
}
