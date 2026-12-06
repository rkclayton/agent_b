package tools

import (
	"context"
	"os"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/session"
)

// Item 34a: after integration, the registered tool's own call answers a
// technical request with the specialist source among its engines. Live and
// opt-in, like the benchmark.
func TestSpecialistSourcesThroughTheTool34a(t *testing.T) {
	if os.Getenv("AGENTB_SEARCH_BENCH") == "" {
		t.Skip("set AGENTB_SEARCH_BENCH to run the live check")
	}
	cfg := config.Defaults(t.TempDir())
	tool := NewWebSearch(NewFetch(cfg.Tools.Fetch), cfg.Tools.WebSearch)
	for query, engine := range map[string]string{"powershell Get-ChildItem recurse filter": "microsoft_learn", "javascript Array.prototype.flatMap": "mdn"} {
		detail := tool.CallDetailed(context.Background(), &session.Session{ID: "chat"}, map[string]any{"query": query})
		if detail.Err != nil {
			t.Fatalf("%s: %v", query, detail.Err)
		}
		t.Logf("%s:\n%s", query, detail.Content[:min(len(detail.Content), 700)])
		if !strings.Contains(detail.Content, engine) {
			t.Fatalf("%s did not answer %q", engine, query)
		}
	}
}
