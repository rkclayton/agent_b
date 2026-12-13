package agent

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

type fixtureRuntimeIdentity struct {
	unprovisionedTool
	missing bool
}

func (t *fixtureRuntimeIdentity) PreflightServiceIdentity() error {
	if t.missing {
		return errors.New("fixture identity unavailable")
	}
	return nil
}

func TestAssembledRequestsUseCurrentExecutionIdentity37s(t *testing.T) {
	requests := make(chan string, 8)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var body struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil || !body.Stream {
			http.NotFound(w, request)
			return
		}
		for _, message := range body.Messages {
			if message.Role == "system" {
				requests <- message.Content
				break
			}
		}
		streamReply(t, w, "The fixture is complete.")
	}))
	defer model.Close()
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Context.Accounting = "estimated"
	connection := cfg.Connections[0]
	connection.BaseURL, connection.Model = model.URL, "fixture-model"
	connection.Context.NCtx = 32 * 1024
	connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = true, true
	cfg.Connections[0] = connection
	observed := &fixtureRuntimeIdentity{unprovisionedTool: unprovisionedTool{name: "read_file"}}
	shell := tools.NewShell(cfg.Shell)
	registry := tools.New(observed, shell)
	runner := NewRunner(events.NewBus(), registry, &PromptRenderer{text: "system {{network_boundary}}"}, cfg.Connection, func() config.Config { return cfg })
	chat := &session.Session{ID: "fixture", Workspace: root, Runnable: true, ConnectionID: connection.ID, Role: "b",
		ToolsEnabled: map[string]bool{"read_file": true, "shell": true}, ToolCalls: map[string]int{}}
	for _, check := range []struct {
		label                                           string
		split, override, unavailable, scheduled, helper bool
		want                                            tools.ExecutionIdentity
	}{
		{label: "ordinary", want: tools.ExecutionUser},
		{label: "scheduled service", split: true, scheduled: true, want: tools.ExecutionService},
		{label: "unavailable service", split: true, unavailable: true, want: tools.ExecutionUnavailable},
		{label: "helper override", split: true, override: true, helper: true, want: tools.ExecutionOverride},
		{label: "resumed process mode", want: tools.ExecutionUser},
	} {
		t.Run(check.label, func(t *testing.T) {
			cfg.Shell.ServiceAccount.Enabled, cfg.Shell.OperatorContext = check.split, check.override
			observed.missing = check.unavailable
			shell.Configure(cfg)
			ctx := t.Context()
			if check.scheduled {
				ctx = session.WithScheduledRun(ctx)
			}
			chat.Role, chat.ParentSessionID = "b", ""
			if check.helper {
				chat.Role, chat.ParentSessionID = "e", "fixture-parent"
			}
			chat.Append(events.Message{ID: check.label, Role: "user", Content: "Reply to the fixture.", Category: "history"})
			if reason, detail, _ := runner.Run(ctx, chat, check.label); reason != "done" {
				t.Fatalf("fixture stopped with %q: %s", reason, detail)
			}
			select {
			case system := <-requests:
				if !strings.Contains(system, "Command execution: "+string(check.want)+".") ||
					!check.split && strings.Contains(strings.ToLower(system), "service identity") {
					t.Fatalf("request used stale command guidance: %q", system)
				}
			default:
				t.Fatal("no serialized system message was captured")
			}
		})
	}
}
