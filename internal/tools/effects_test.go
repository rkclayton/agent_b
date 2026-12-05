package tools

import (
	"net/http"
	"strings"
	"testing"

	"harness/internal/config"
)

func TestEffectsPreserveToolDecisions33x(t *testing.T) {
	service := NewCallService(map[string]config.Service{"depot": {RequireConfirmation: true}})
	defer service.Close()
	registry := New(service)
	for _, test := range []struct {
		name string
		args map[string]any
		want string
		read bool
	}{
		{"shell", map[string]any{"command": "Get-Content -LiteralPath 'fixture.txt'"}, "recognized file read", false},
		{"shell", map[string]any{"command": "Set-Content -LiteralPath 'fixture.txt' -Value 'sample'"}, "possible file write", false},
		{"shell", map[string]any{"command": "Invoke-Expression $unknown"}, "may read or change", false},
		{"call_service", map[string]any{"method": http.MethodGet}, "HTTP read request", true},
		{"call_service", map[string]any{"method": http.MethodPost}, "may change remote state", false},
		{"read_file", nil, "Reads files", true},
		{"web_search", nil, "Sends search terms", true},
		{"unclassified", nil, "Effects unknown", false},
	} {
		if got := registry.Effect(test.name, test.args); !strings.Contains(got, test.want) {
			t.Errorf("%s effect = %q, want %q", test.name, got, test.want)
		}
		if read := registry.Reads(test.name, test.args); read != test.read {
			t.Errorf("%s parallel read = %v", test.name, read)
		}
	}
	if !registry.PolicyApprovalRequired("call_service", config.ApprovalModeBoundaryOnly, map[string]any{"service": "depot", "method": http.MethodGet}) {
		t.Fatal("the connector's confirmation policy changed")
	}
}
