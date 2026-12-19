package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/session"
)

// Item 351 check 3: a bare "/" under an origin reaches the origin's root, by name and by
// URL; "list" sent to an HTTP service is answered with one sentence naming what to send,
// and reaches nothing; the schema says list is for MCP services.
func TestCallServiceRootPathAndListOnHTTP351(t *testing.T) {
	var got []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.RequestURI())
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	tool := NewCallService(map[string]config.Service{"alerts": testService(server.URL, "none"), "prefixed": testService(server.URL+"/api/v2", "none")})
	tool.SetHTTPClientForTest(server.Client())
	call := func(args map[string]any) CallDetail {
		return tool.CallDetailed(context.Background(), &session.Session{}, args)
	}
	for _, args := range []map[string]any{
		{"service": "alerts", "method": "GET", "path": "/"},
		{"service": server.URL, "method": "GET", "path": "/"},
		{"service": server.URL + "/", "method": "GET", "path": "/"},
	} {
		before := len(got)
		if detail := call(args); detail.Err != nil {
			t.Fatalf("%v: %v", args, detail.Err)
		}
		if len(got) != before+1 || got[before] != "/" {
			t.Fatalf("%v: requests %v, want one at /", args, got[before:])
		}
	}
	if detail := call(map[string]any{"service": "prefixed", "method": "GET", "path": "/"}); detail.Err != nil || got[len(got)-1] != "/api/v2" {
		t.Fatalf("a bare / must reach the prefixed base: %v, requests %v", detail.Err, got)
	}
	before := len(got)
	detail := call(map[string]any{"service": "alerts", "list": true})
	if detail.Err == nil || detail.Err.Error() != `service "alerts" is an HTTP service: list is for MCP services; send method (for example GET) and path` {
		t.Fatalf("list on HTTP: %v", detail.Err)
	}
	if len(got) != before {
		t.Fatal("list on an HTTP service reached the server")
	}
	if strings.Count(detail.Err.Error(), ".") > 0 {
		t.Fatal("more than one sentence")
	}
	schema := tool.Schema()["properties"].(map[string]any)["list"].(map[string]any)["description"].(string)
	if !strings.HasPrefix(schema, "MCP services only") || !strings.Contains(callServiceShapes, `"list":true} (MCP only)`) {
		t.Fatalf("list still reads as a general argument: %q", schema)
	}
}
