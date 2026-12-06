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

// Item 343 check 4: under an origin base a leading slash is the same path, for a
// registered service and a direct URL; under a prefixed base it is refused with
// the base-relative form and the URL it reaches; cross-host, traversal and
// encoded separators are refused before any request; an empty call says what to
// send. Each valid call reaches the server exactly once, at the exact URI.
func TestCallServicePathsAgainstASyntheticHTTPSServer343(t *testing.T) {
	var got []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.RequestURI())
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	origin := NewCallService(map[string]config.Service{
		"alerts":   testService(server.URL, "none"),
		"prefixed": testService(server.URL+"/api/v2", "none"),
	})
	origin.SetHTTPClientForTest(server.Client())
	call := func(args map[string]any) CallDetail {
		t.Helper()
		return origin.CallDetailed(context.Background(), &session.Session{}, args)
	}

	for _, test := range []struct {
		name string
		args map[string]any
		uri  string
	}{
		{"registered, leading slash", map[string]any{"service": "alerts", "method": "GET", "path": "/agent/v1/alerts"}, "/agent/v1/alerts"},
		{"registered, no slash", map[string]any{"service": "alerts", "method": "GET", "path": "agent/v1/alerts"}, "/agent/v1/alerts"},
		{"direct URL, leading slash, query", map[string]any{"service": server.URL + "/", "method": "GET", "path": "/agent/v1/alerts?limit=5"}, "/agent/v1/alerts?limit=5"},
		{"direct URL, no slash", map[string]any{"service": server.URL, "method": "GET", "path": "agent/v1/alerts"}, "/agent/v1/alerts"},
		{"prefixed base, relative", map[string]any{"service": "prefixed", "method": "GET", "path": "items"}, "/api/v2/items"},
		{"full URL on the registered host", map[string]any{"service": "alerts", "method": "GET", "path": server.URL + "/agent/v1/status"}, "/agent/v1/status"},
	} {
		before := len(got)
		if detail := call(test.args); detail.Err != nil {
			t.Fatalf("%s: %v", test.name, detail.Err)
		}
		if len(got) != before+1 || got[len(got)-1] != test.uri {
			t.Fatalf("%s: requests %v, want one at %s", test.name, got[before:], test.uri)
		}
	}

	for _, test := range []struct {
		name, want string
		args       map[string]any
	}{
		{"prefixed base, leading slash", `send "items" to reach ` + server.URL + `/api/v2/items`, map[string]any{"service": "prefixed", "method": "GET", "path": "/items"}},
		{"cross-host", "", map[string]any{"service": "alerts", "method": "GET", "path": "https://elsewhere.example.test/x"}},
		{"protocol-relative", "", map[string]any{"service": "alerts", "method": "GET", "path": "//elsewhere.example.test/x"}},
		{"traversal", "escape", map[string]any{"service": "prefixed", "method": "GET", "path": "../secret"}},
		{"encoded separator", "escape", map[string]any{"service": "alerts", "method": "GET", "path": "a%2f..%2fb"}},
		{"empty call", `"service":"<registered name or https URL>","method":"GET"`, map[string]any{}},
		{"missing method", "registered services: alerts, prefixed", map[string]any{"service": "alerts", "path": "x"}},
	} {
		before := len(got)
		detail := call(test.args)
		if detail.Err == nil || !strings.Contains(detail.Err.Error(), test.want) {
			t.Fatalf("%s: err=%v, want it to contain %q", test.name, detail.Err, test.want)
		}
		if len(got) != before {
			t.Fatalf("%s: a request was sent before refusing: %v", test.name, got[before:])
		}
	}
}
