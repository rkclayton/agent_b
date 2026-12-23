package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
)

// item 3cx: the window itself asks for a model, so no page sends anyone to a wizard;
// /setup is only Settings' Add model page.
func TestFirstRunOpensTheChatAndSetupIsOnlyFromSettings3cx(t *testing.T) {
	webDir := t.TempDir()
	for name, body := range map[string]string{"index.html": "workspace", "setup.html": "setup"} {
		if err := os.WriteFile(filepath.Join(webDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Defaults(t.TempDir())
	cfg.Connections = []config.Connection{}
	cfg.Agents = []config.Agent{}
	server := newTestServer(t, &cfg, filepath.Join(t.TempDir(), "harness.json"), webDir, RuntimeRoots{Application: t.TempDir()}, events.NewBus())

	chat := httptest.NewRecorder()
	server.Handler().ServeHTTP(chat, httptest.NewRequest(http.MethodGet, "/chat", nil))
	if chat.Code != http.StatusOK || strings.TrimSpace(chat.Body.String()) != "workspace" {
		t.Fatalf("first-run response=%d %q", chat.Code, chat.Body.String())
	}
	redirect := httptest.NewRecorder()
	server.Handler().ServeHTTP(redirect, httptest.NewRequest(http.MethodGet, "/setup", nil))
	if redirect.Code != http.StatusTemporaryRedirect || redirect.Header().Get("Location") != "/chat" {
		t.Fatalf("setup response=%d location=%q", redirect.Code, redirect.Header().Get("Location"))
	}
	setup := httptest.NewRecorder()
	server.Handler().ServeHTTP(setup, httptest.NewRequest(http.MethodGet, "/setup?from=settings", nil))
	if setup.Code != http.StatusOK || strings.TrimSpace(setup.Body.String()) != "setup" {
		t.Fatalf("setup response=%d %q", setup.Code, setup.Body.String())
	}
	skipped := httptest.NewRecorder()
	server.Handler().ServeHTTP(skipped, httptest.NewRequest(http.MethodGet, "/chat?setup=skip", nil))
	if skipped.Code != http.StatusOK || strings.TrimSpace(skipped.Body.String()) != "workspace" {
		t.Fatalf("skip response=%d %q", skipped.Code, skipped.Body.String())
	}
}

func TestLocalDetectionEndpointReturnsDetectorReport(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	server := newTestServer(t, &cfg, filepath.Join(t.TempDir(), "harness.json"), t.TempDir(), RuntimeRoots{Application: t.TempDir()}, events.NewBus())
	server.detectLocal = func(context.Context) (any, error) {
		return map[string]any{"supported": true, "recommendation_memory_bytes": 32 << 30}, nil
	}
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/local-detection", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"supported":true`) {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
}

func TestInstallModelDraftProtectedAndClaimedOnce(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows DPAPI")
	}
	dir := t.TempDir()
	const key = "fixture-model-key"
	if err := StageInstallModel(dir, "http://127.0.0.1:8080", key); err != nil {
		t.Fatal(err)
	}
	encrypted, err := os.ReadFile(installModelStore(dir).Path())
	if err != nil || strings.Contains(string(encrypted), key) {
		t.Fatal("setup draft key was not encrypted")
	}
	cfg := config.Defaults(dir)
	server := newTestServer(t, &cfg, filepath.Join(dir, "harness.json"), t.TempDir(), RuntimeRoots{Data: dir}, events.NewBus())
	get := httptest.NewRecorder()
	server.Handler().ServeHTTP(get, httptest.NewRequest(http.MethodPost, "/api/config/install-model", nil))
	if get.Code != http.StatusUnauthorized {
		t.Fatal("uncredentialed browser could claim the draft")
	}
	for _, want := range []bool{true, false} {
		result := httptest.NewRecorder()
		server.takeInstallModel(result, httptest.NewRequest(http.MethodPost, "/api/config/install-model", nil))
		if result.Code != http.StatusOK || strings.Contains(result.Body.String(), key) != want || result.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("setup draft not claimed once, status %d", result.Code)
		}
	}
}
