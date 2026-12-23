package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
)

// About waits for Windows' decision on the running file; there is no signing API.
func TestSignatureIsReadOnlyBuildStatusAndHasNoAPI2jw(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: root}, events.NewBus())
	server.CheckSignature()
	status := httptest.NewRecorder()
	server.state(status, httptest.NewRequest(http.MethodGet, "/api/state?about=1", nil))
	var about struct{ Signature struct{ Status string } }
	want := "NotSigned" // a test binary is not signed
	if runtime.GOOS != "windows" {
		want = ""
	}
	if err := json.Unmarshal(status.Body.Bytes(), &about); status.Code != http.StatusOK || err != nil || about.Signature.Status != want {
		t.Fatalf("signature status: %d %s, %v", status.Code, status.Body, err)
	}
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/signing", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("signing endpoint status=%d body=%s", response.Code, response.Body)
	}
}
