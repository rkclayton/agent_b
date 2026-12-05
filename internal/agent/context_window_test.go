package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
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

func TestVerifiedRuntimeWindowIsUsedOnTheNextRequest(t *testing.T) {
	type completion struct {
		Model     string `json:"model"`
		MaxTokens int    `json:"max_tokens"`
	}
	requests := make(chan completion, 3)
	runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var request completion
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		requests <- request
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "Done."}, "finish_reason": "stop"}}})
	}, func(c *config.Config) { c.Context.Accounting = "estimated" })
	defer closeServer()
	connection, _ := runner.connection("main")
	connection.Context.NCtx = 90000
	connection.Capabilities.NCtx = 100000
	served := 8192
	runner.SetReportedWindow(func(candidate *config.Connection) int {
		if candidate.ID != connection.ID || candidate.Model != connection.Model {
			t.Errorf("window lookup resolved the wrong model")
		}
		return served
	})
	for _, expected := range []int{8192, 100000} {
		served = expected
		if served == 100000 {
			connection.Context.NCtx = served
			item.Append(events.Message{ID: "next", Role: "user", Content: "Check the new window.", Tokens: 6})
		}
		reason, detail, _ := runner.Run(t.Context(), item, "verify-window")
		if reason != "done" {
			t.Fatalf("window=%d reason=%s detail=%s", served, reason, detail)
		}
		request := <-requests
		budget := item.Snapshot().Budget
		if budget.NCtx != served || budget.Reserve <= 0 || budget.Ceiling <= 0 || request.Model != connection.Model || request.MaxTokens <= 0 || request.MaxTokens >= served {
			t.Fatalf("window=%d request=%+v budget=%+v", served, request, budget)
		}
		if served == 8192 && connection.Context.NCtx != 90000 || connection.Capabilities.NCtx != 100000 {
			t.Fatal("runtime window replaced saved settings or the recorded probe")
		}
	}
	if len(requests) != 0 {
		t.Fatal("a verified budget needed extra requests")
	}
}

func TestSmallVerifiedWindowStopsWithAnActionWhenCompactionCannotFit(t *testing.T) {
	var completions, summaries atomic.Int32
	runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request.Stream {
			completions.Add(1)
			http.Error(w, "prompt was too long", http.StatusBadRequest)
			return
		}
		summaries.Add(1)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Keep the current task."},"finish_reason":"stop"}]}`))
	}, func(c *config.Config) { c.Context.Accounting = "estimated" })
	defer closeServer()
	connection, _ := runner.connection("main")
	connection.Context.NCtx = 90000
	runner.SetReportedWindow(func(*config.Connection) int { return 8192 })
	item.Append(events.Message{ID: "large-task", Role: "user", Content: strings.Repeat("whole task ", 4000), Tokens: 12000})
	reason, detail, _ := runner.Run(t.Context(), item, "too-large")
	if reason != "context_exhausted" || !strings.Contains(detail, "choose a model with more context") || completions.Load() != 0 || summaries.Load() > 1 {
		t.Fatalf("window did not converge: reason=%s detail=%q completions=%d summaries=%d", reason, detail, completions.Load(), summaries.Load())
	}
}
