package tools

import (
	"harness/internal/session"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPToolFailureReasons(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "unavailable", 503) }))
	defer server.Close()
	fetch := NewFetch(fetchTestConfig())
	result := fetch.CallDetailed(t.Context(), &session.Session{}, map[string]any{"url": server.URL})
	if declaredClass(result.Err) != "unavailable" || !strings.Contains(result.Err.Error(), "503") {
		t.Fatalf("fetch: %v", result.Err)
	}
	t.Log(result.Err, declaredClass(result.Err))
	server.Close()
	service := NewCallService(nil)
	result = service.CallDetailed(t.Context(), &session.Session{}, map[string]any{"service": server.URL, "method": "GET"})
	if declaredClass(result.Err) != "not_found" || !strings.Contains(result.Err.Error(), "connection refused") {
		t.Fatalf("service: %v", result.Err)
	}
	t.Log(result.Metadata["service_error"], declaredClass(result.Err))
}
