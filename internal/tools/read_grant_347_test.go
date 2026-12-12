package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/session"
)

// Item 347: a helper's read-only grant is enforced before any credential or
// network use — one destination, GET and HEAD, no connector changes, no
// redirect to another origin — and the saved key is attached without the
// helper ever seeing it or any other binding.
func TestReadGrantRestrictsTheHelper347(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows protects the fixture credential store")
	}
	var hits, elsewhere atomic.Int32
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	var seenKey atomic.Value
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		seenKey.Store(r.Header.Get("Authorization"))
		if r.URL.Path == "/away" {
			http.Redirect(w, r, other.URL+"/taken", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"items":["one"]}`))
	}))
	defer server.Close()
	vault := credential.NewVault(t.TempDir())
	if err := vault.Put("notes-key", server.URL, "", "synthetic-secret-347"); err != nil {
		t.Fatal(err)
	}
	if err := vault.Put("unrelated-key", "https://unrelated.example.test", "", "unrelated-secret"); err != nil {
		t.Fatal(err)
	}
	notes := config.Service{Kind: "http", BaseURL: server.URL, Auth: "none", AllowedMethods: []string{"GET", "POST"}, TimeoutS: 5, MaxBodyKB: 64}
	tool := NewCallService(map[string]config.Service{
		"notes":   notes,
		"tools":   {Kind: "mcp", BaseURL: server.URL + "/mcp", Auth: "none", TimeoutS: 5, MaxBodyKB: 64},
		"writing": {Kind: "http", BaseURL: server.URL, Auth: "none", AllowedMethods: []string{"POST"}, TimeoutS: 5, MaxBodyKB: 64},
	})
	tool.SetVault(vault)
	tool.SetHTTPClientForTest(server.Client())

	// grants that cannot be used are refused up front
	for value, want := range map[string]string{"tools": "MCP", "writing": "GET or HEAD", "http://plain.example.test": "https origin", "https://api.example.test/v1": "https origin"} {
		if _, _, err := tool.ValidateReadGrant(value); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("grant %q: %v", value, err)
		}
	}
	grant, label, err := tool.ValidateReadGrant("notes")
	if err != nil || grant != "notes" || label != "notes" {
		t.Fatalf("registered grant: %q %q %v", grant, label, err)
	}

	helper := &session.Session{ID: "helper", ReadGrant: "notes"}
	detail := tool.CallDetailed(context.Background(), helper, map[string]any{"service": "notes", "method": "GET", "path": "items"})
	if detail.Err != nil || !strings.Contains(detail.Content, "one") || seenKey.Load() != "Bearer synthetic-secret-347" || strings.Contains(detail.Content, "synthetic-secret-347") {
		t.Fatalf("allowed read: %+v key=%v", detail, seenKey.Load())
	}
	before := hits.Load()
	for name, args := range map[string]map[string]any{
		"a write":            {"service": "notes", "method": "POST", "path": "items", "body": map[string]any{"x": 1}},
		"another service":    {"service": "writing", "method": "GET", "path": "items"},
		"another origin":     {"service": "https://unrelated.example.test", "method": "GET"},
		"a connector change": {"connector": map[string]any{"operation": "remove", "entry": map[string]any{"name": "notes"}}},
	} {
		detail := tool.CallDetailed(context.Background(), helper, args)
		if detail.Err == nil || !strings.Contains(detail.Err.Error(), "refused") || detail.Metadata["class"] != "denied" {
			t.Fatalf("%s was not refused: %+v", name, detail)
		}
	}
	if hits.Load() != before {
		t.Fatal("a refused call reached the network")
	}
	detail = tool.CallDetailed(context.Background(), helper, map[string]any{"service": "notes", "method": "GET", "path": "away"})
	if detail.Err == nil || !strings.Contains(detail.Err.Error(), "redirect was not followed") || elsewhere.Load() != 0 {
		t.Fatalf("cross-origin redirect: %+v elsewhere=%d", detail, elsewhere.Load())
	}

	// an https origin grant: direct calls on that origin, its key attached
	origin, _, err := tool.ValidateReadGrant(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	byOrigin := &session.Session{ID: "helper-2", ReadGrant: origin}
	seenKey.Store("")
	detail = tool.CallDetailed(context.Background(), byOrigin, map[string]any{"service": server.URL + "/items", "method": "GET"})
	if detail.Err != nil || seenKey.Load() != "Bearer synthetic-secret-347" {
		t.Fatalf("origin grant: %+v key=%v", detail, seenKey.Load())
	}

	// The desktop gets scoped lookup. The helper sees only its approved destination.
	parentSchema, _ := json.Marshal(tool.Schema())
	if !strings.Contains(string(parentSchema), "credential_lookup") || strings.Contains(string(parentSchema), "unrelated") {
		t.Fatal("desktop schema must offer scoped lookup without listing bindings")
	}
	scoped := ScopeReadGrant([]any{map[string]any{"type": "function", "function": map[string]any{"name": "call_service", "description": "x", "parameters": tool.Schema()}}}, "notes")
	text, _ := json.Marshal(scoped)
	for _, hidden := range []string{"unrelated", "synthetic-secret", "connector", "notes-key", "credential_lookup"} {
		if strings.Contains(string(text), hidden) {
			t.Fatalf("the helper's schema shows %q: %s", hidden, text)
		}
	}
}
