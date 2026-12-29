package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

type grantFixture struct {
	runner        *Runner
	parent        *session.Session
	bus           *events.Bus
	helperCalls   atomic.Int32
	repeatRequest atomic.Bool
	serviceHits   atomic.Int32
	serviceKey    atomic.Value
	helperBodies  []string
	bodiesMu      sync.Mutex
}

// newGrantFixture: a helper model that reads the notes service once through
// call_service and reports what it got; a disposable HTTPS service holding a
// synthetic key; a parent whose agent has the given tools on.
func newGrantFixture(t *testing.T, enabled map[string]bool, confirm bool) *grantFixture {
	t.Helper()
	f := &grantFixture{}
	if runtime.GOOS != "windows" {
		t.Skip("Windows protects the fixture credential store")
	}
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.serviceHits.Add(1)
		f.serviceKey.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"items":["first note"]}`))
	}))
	t.Cleanup(service.Close)
	helper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.bodiesMu.Lock()
		f.helperBodies = append(f.helperBodies, string(body))
		f.bodiesMu.Unlock()
		if f.helperCalls.Add(1) == 1 || f.repeatRequest.Load() {
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "read-notes", "type": "function", "function": map[string]any{"name": "call_service", "arguments": `{"service":"notes","method":"GET","path":"items"}`}}}}, "finish_reason": "tool_calls"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
			return
		}
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &request)
		last := ""
		for _, message := range request.Messages {
			if message.Role == "tool" {
				last, _ = message.Content.(string)
			}
		}
		answer := "the service said: " + last
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": answer}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
	}))
	t.Cleanup(helper.Close)
	cfg := config.Defaults(t.TempDir())
	cfg.Context.Accounting, cfg.Approval.Mode = "estimated", config.ApprovalModeMutating
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", helper.URL, "fake"
	connection.Capabilities.NCtx, connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = 32768, true, true
	connection.Context.NCtx, connection.Context.ReserveOutput = 32768, 2048
	cfg.Connections = []config.Connection{connection}
	notes := config.Service{Kind: "http", BaseURL: service.URL, Auth: "none", AllowedMethods: []string{"GET", "POST"}, TimeoutS: 5, MaxBodyKB: 64, RequireConfirmation: confirm}
	cfg.Services = map[string]config.Service{"notes": notes}
	callService := tools.NewCallService(cfg.Services)
	vault := credential.NewVault(t.TempDir())
	if err := vault.Put("notes-key", service.URL, "", "synthetic-secret-347"); err != nil {
		t.Fatal(err)
	}
	if err := vault.Put("unrelated-key", "https://unrelated.example.test", "", "unrelated-secret"); err != nil {
		t.Fatal(err)
	}
	callService.SetVault(vault)
	callService.SetHTTPClientForTest(service.Client())
	delegate := tools.NewDelegate()
	registry := tools.New(tools.NewReadFile(cfg.Tools.ReadFile), tools.NewFetch(cfg.Tools.Fetch), tools.NewWebSearch(tools.NewFetch(cfg.Tools.Fetch), cfg.Tools.WebSearch), callService, delegate)
	f.bus = events.NewBus()
	f.runner = NewRunner(f.bus, registry, &PromptRenderer{text: "system", delegate: "helper"}, func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }, func() config.Config { return cfg })
	f.runner.BindDelegate(delegate)
	f.parent = &session.Session{ID: "chat", ConnectionID: "main", Workspace: t.TempDir(), Runnable: true, Run: session.RunState{RunID: "run", Status: "running"}, ToolsEnabled: enabled, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	return f
}

// 2rt check 12: the helper's tools are derived from what would dispatch; a
// capability that is off is named with its reason before any helper turn.
func TestHelperToolsComeFromWhatWouldDispatch2rt12(t *testing.T) {
	f := newGrantFixture(t, map[string]bool{"read_file": true, "fetch_url": true, "delegate": true}, false)
	description := f.runner.describeHelperTools(f.runner.offeredTools(f.parent))
	if !strings.Contains(description, "read_file, fetch_url") || strings.Contains(description, "web_search") || strings.Contains(description, "read_service") {
		t.Fatalf("description for fetch_url alone: %q", description)
	}
	for _, request := range []tools.DelegateRequest{
		{Task: "search", Tools: []string{"web_search"}},
		{Task: "read", ReadService: "notes"},
		{Task: "change", Tools: []string{"write_file"}},
	} {
		if _, err := f.runner.runDelegate(context.Background(), f.parent, request); err == nil {
			t.Fatalf("%+v was not refused", request)
		} else if request.ReadService == "" && !strings.Contains(err.Error(), request.Tools[0]) {
			t.Fatalf("the refusal does not name %s: %v", request.Tools[0], err)
		}
	}
	if f.helperCalls.Load() != 0 {
		t.Fatalf("a refused helper spent %d model calls", f.helperCalls.Load())
	}
	plan, err := f.runner.planHelper(f.parent, tools.DelegateRequest{Task: "x"})
	if err != nil || !slices.Equal(plan.Tools, []string{"read_file", "fetch_url"}) {
		t.Fatalf("fetch_url alone: %+v %v", plan, err)
	}
	f.parent.ToolsEnabled["web_search"] = true
	plan, err = f.runner.planHelper(f.parent, tools.DelegateRequest{Task: "x", Tools: []string{"web_search"}})
	if err != nil || !slices.Contains(plan.Tools, "web_search") {
		t.Fatalf("web_search enabled and permitted: %+v %v", plan, err)
	}
	if plan, _ := f.runner.planHelper(f.parent, tools.DelegateRequest{Task: "x"}); slices.Contains(plan.Tools, "web_search") {
		t.Fatal("web_search was given without being asked for")
	}
}

// Item 347: a delegated turn reads one service through its grant, with both
// approval outcomes; the helper never sees the key or unrelated bindings, the
// default helper has no service access, and the grant ends with the task.
func TestHelperReadsOneServiceThroughItsGrant347(t *testing.T) {
	for _, decision := range []string{"once", "deny"} {
		t.Run(decision, func(t *testing.T) {
			f := newGrantFixture(t, map[string]bool{"read_file": true, "fetch_url": true, "call_service": true, "delegate": true}, true)
			stream, unsubscribe := f.bus.Subscribe()
			defer unsubscribe()
			go func() {
				for event := range stream {
					if event.Type == events.ApprovalRequired {
						data := event.Data.(map[string]any)
						_ = f.runner.Gate().Decide(event.SessionID, data["call_id"].(string), decision)
						return
					}
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			result, err := f.runner.runDelegate(ctx, f.parent, tools.DelegateRequest{Task: "list the notes", ReadService: "notes"})
			if err != nil {
				t.Fatal(err)
			}
			if result.Grant != "notes" || !slices.Contains(result.Tools, "call_service") {
				t.Fatalf("result=%+v", result)
			}
			switch decision {
			case "once":
				if f.serviceHits.Load() != 1 || f.serviceKey.Load() != "Bearer synthetic-secret-347" || !strings.Contains(result.Summary, "first note") {
					t.Fatalf("approved: hits=%d key=%v summary=%q", f.serviceHits.Load(), f.serviceKey.Load(), result.Summary)
				}
			case "deny":
				if f.serviceHits.Load() != 0 || strings.Contains(result.Summary, "first note") {
					t.Fatalf("denied: hits=%d summary=%q", f.serviceHits.Load(), result.Summary)
				}
			}
			f.bodiesMu.Lock()
			seen := strings.Join(f.helperBodies, "\n")
			f.bodiesMu.Unlock()
			for _, hidden := range []string{"synthetic-secret-347", "unrelated", "notes-key"} {
				if strings.Contains(seen, hidden) {
					t.Fatalf("the helper saw %q", hidden)
				}
			}
			if !strings.Contains(seen, "Read notes with GET or HEAD") {
				t.Fatal("the helper was not offered the scoped call_service")
			}
		})
	}

	// the default helper has no authenticated service access, and a grant
	// does not outlive its task
	f := newGrantFixture(t, map[string]bool{"read_file": true, "call_service": true, "delegate": true}, false)
	plan, err := f.runner.planHelper(f.parent, tools.DelegateRequest{Task: "x"})
	if err != nil || slices.Contains(plan.Tools, "call_service") || plan.Grant != "" {
		t.Fatalf("default helper: %+v %v", plan, err)
	}
	if _, err := f.runner.runDelegate(context.Background(), f.parent, tools.DelegateRequest{Task: "read", ReadService: "notes"}); err != nil {
		t.Fatal(err)
	}
	f.helperCalls.Store(0)
	f.serviceHits.Store(0)
	f.bodiesMu.Lock()
	f.helperBodies = nil
	f.bodiesMu.Unlock()
	// Repeat the same request on all three attempts. Without a grant the
	// service must stay unavailable through recovery and exhaustion.
	f.repeatRequest.Store(true)
	f.runner.modelRetryDelays = []time.Duration{0, 0, 0}
	_, err = f.runner.runDelegate(context.Background(), f.parent, tools.DelegateRequest{Task: "read again"})
	f.bodiesMu.Lock()
	reused := strings.Join(f.helperBodies, "|")
	f.bodiesMu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "not offered") || f.helperCalls.Load() != 3 || f.serviceHits.Load() != 0 || strings.Contains(reused, `"name":"call_service"`) {
		t.Fatalf("a later helper without a grant reached the service: err=%v hits=%d", err, f.serviceHits.Load())
	}
}
