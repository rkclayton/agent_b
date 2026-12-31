package web

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/tools"
)

func TestTrayExitWaitsForTheExistingRunConfirmation(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			fmt.Fprint(w, `{"data":[{"id":"test-model"}]}`)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer model.Close()
	defer close(release)
	server, registry, writers, _, cfg, root := consoleServer(t)
	defer writers.Close()
	cfg.Connections[0].BaseURL = model.URL
	prompt := filepath.Join(root, "system.md")
	if err := os.WriteFile(prompt, []byte("system"), 0o600); err != nil {
		t.Fatal(err)
	}
	renderer, err := agent.LoadTemplate(prompt)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(server.bus, tools.New(), renderer, server.Connection, server.ConfigSnapshot)
	scheduler := agent.NewScheduler(runner, registry, server.bus, server.ConfigSnapshot)
	server.SetRuntime(scheduler, runner, renderer)
	defer scheduler.EndForAppClose()
	quit := make(chan struct{}, 1)
	server.SetAppQuit(func() { quit <- struct{}{} })
	chat, err := registry.Create("Tray test", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := scheduler.Submit(ctx, chat.ID, "Fixture run"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("stand-in did not receive the run")
	}
	if server.AppCloseRequested("tray") {
		t.Fatal("tray Exit bypassed the active run")
	}
	view := httptest.NewRecorder()
	server.appCloseEndpoint(view, httptest.NewRequest(http.MethodGet, "/api/app-close", nil))
	if !strings.Contains(view.Body.String(), `"tray_pending":true`) || !strings.Contains(view.Body.String(), chat.ID) {
		t.Fatalf("new window could not recover the tray question: %s", view.Body)
	}
	if got := postConsole(t, server, "/api/app-close", `{"action":"keep-working"}`); got.Code != http.StatusOK {
		t.Fatalf("Keep working returned %d", got.Code)
	}
	if server.trayClosePending.Load() || !chat.IsRunning() || len(quit) != 0 {
		t.Fatal("Keep working changed the run or left its tray question pending")
	}
	if server.AppCloseRequested("tray") {
		t.Fatal("second tray Exit bypassed the active run")
	}
	if got := postConsole(t, server, "/api/app-close", `{"action":"end"}`); got.Code != http.StatusAccepted {
		t.Fatalf("confirmed Exit returned %d: %s", got.Code, got.Body)
	}
	select {
	case <-quit:
	case <-ctx.Done():
		t.Fatal("confirmed Exit did not request application shutdown")
	}
	if server.trayClosePending.Load() || chat.IsRunning() {
		t.Fatal("confirmed Exit left a pending question or a working run")
	}
}
