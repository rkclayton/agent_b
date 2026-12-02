package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"harness/internal/config"
)

func TestResolveContextWindowOrderNeverReturnsZero(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"default_generation_settings":{"n_ctx":70000},"n_ctx":60000}`))
	}))
	defer server.Close()
	base := config.Connection{ID: "fresh", Label: "Fresh model", BaseURL: server.URL, Context: config.Context{ReserveOutput: 10240}}

	connection := base
	connection.Context.NCtx = 90000
	connection.Capabilities.NCtx = 80000
	resolved, source, err := resolveContextWindow(context.Background(), &connection)
	if err != nil || resolved.Context.NCtx != 90000 || source != "connection context size" || requests.Load() != 0 {
		t.Fatalf("connection resolution = n_ctx %d source %q requests %d err %v", resolved.Context.NCtx, source, requests.Load(), err)
	}

	connection = base
	connection.Capabilities.NCtx = 80000
	resolved, source, err = resolveContextWindow(context.Background(), &connection)
	if err != nil || resolved.Context.NCtx != 80000 || source != "probed n_ctx" || requests.Load() != 0 {
		t.Fatalf("probe resolution = n_ctx %d source %q requests %d err %v", resolved.Context.NCtx, source, requests.Load(), err)
	}

	connection = base
	resolved, source, err = resolveContextWindow(context.Background(), &connection)
	if err != nil || resolved.Context.NCtx != 70000 || source != "per-slot /props n_ctx" || requests.Load() != 1 {
		t.Fatalf("props resolution = n_ctx %d source %q requests %d err %v", resolved.Context.NCtx, source, requests.Load(), err)
	}
}

func TestResolveContextWindowRefusesUnknownByConnectionName(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	connection := config.Connection{ID: "fresh", Label: "My model", BaseURL: server.URL}
	resolved, _, err := resolveContextWindow(context.Background(), &connection)
	if resolved != nil || err == nil || !strings.Contains(err.Error(), `connection "My model" context size unknown`) {
		t.Fatalf("resolved=%#v err=%v", resolved, err)
	}
}

func TestRunUsesSavedOrReportedContextWindow339(t *testing.T) {
	for _, fixture := range []struct{ saved, reported, want int }{
		{32768, 16000, 32768},
		{0, 16000, 16000},
	} {
		runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, _ *http.Request) {
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "Done."}, "finish_reason": "stop"}}})
		}, func(*config.Config) {})
		connection, _ := runner.connection("main")
		connection.Context.NCtx, connection.Capabilities.NCtx = fixture.saved, fixture.reported
		reason, _, _ := runner.Run(context.Background(), item, "window")
		closeServer()
		if got := item.Snapshot().Budget.NCtx; reason != "done" || got != fixture.want {
			t.Errorf("saved=%d reported=%d window=%d want=%d stop=%s", fixture.saved, fixture.reported, got, fixture.want, reason)
		}
	}
}
