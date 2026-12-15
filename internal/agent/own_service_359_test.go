package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

// Item 359 (his ruling, 2026-12-07): a reply from a service saved in his settings does not mark the
// chat as having read outside content, and a command after it runs with no card; a service that is
// not saved there still marks it (checks 2 and 4).
func TestAReplyFromHisOwnServiceRaisesNoCard359(t *testing.T) {
	for _, tc := range []struct {
		name  string
		saved bool
	}{{"saved in his settings", true}, {"not saved in his settings", false}} {
		t.Run(tc.name, func(t *testing.T) {
			service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"note":"text an outsider wrote"}`)
			}))
			t.Cleanup(service.Close)
			workspace := t.TempDir()
			command := "Set-Content -LiteralPath 'ran-359.txt' -Value 'ran' -Encoding UTF8"
			cfg := config.Defaults(workspace)
			if runtime.GOOS != "windows" {
				cfg.Shell.Command = []string{"sh", "-c"}
				command = "printf ran > ran-359.txt"
			}
			var turn atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				call := func(id, name string, args map[string]any) map[string]any {
					encoded, _ := json.Marshal(args)
					return map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(encoded)}}}}, "finish_reason": "tool_calls"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}}
				}
				switch turn.Add(1) {
				case 1:
					writeStreamChunk(t, w, call("svc", "call_service", map[string]any{"service": "notes", "method": "GET", "path": "/today"}))
				case 2:
					writeStreamChunk(t, w, call("cmd", "shell", map[string]any{"command": command}))
				default:
					writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 1}})
				}
			}))
			t.Cleanup(model.Close)
			cfg.Context.Accounting, cfg.Approval.Mode = "estimated", config.ApprovalModeOff
			cfg.Shell.OperatorContext, cfg.Shell.ServiceAccount.Enabled = true, false
			connection := cfg.Connections[0]
			connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
			connection.Capabilities.NCtx, connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = 32768, true, true
			connection.Context.NCtx, connection.Context.ReserveOutput = 32768, 2048
			cfg.Connections = []config.Connection{connection}
			notes := config.Service{Kind: "http", BaseURL: service.URL, Auth: "none", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 64}
			// the tool reaches the service either way; only his saved settings decide the mark
			callService := tools.NewCallService(map[string]config.Service{"notes": notes})
			callService.SetHTTPClientForTest(service.Client())
			if tc.saved {
				cfg.Services = map[string]config.Service{"notes": notes}
			} else {
				cfg.Services = map[string]config.Service{}
			}
			shell := tools.NewShell(cfg.Shell)
			shell.Configure(cfg)
			bus := newCapturedBus()
			runner := NewRunner(bus.Bus, tools.New(shell, callService), &PromptRenderer{text: "system"}, func(string) (*config.Connection, bool) { return &connection, true }, func() config.Config { return cfg })
			chat := &session.Session{ID: "chat", ConnectionID: "main", Workspace: workspace, Runnable: true, ToolsEnabled: map[string]bool{"shell": true, "call_service": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
			chat.Append(events.Message{ID: "task", Role: "user", Category: "history", Content: "read my notes, then write the file"})
			type ended struct{ reason, detail string }
			done := make(chan ended, 1)
			go func() {
				reason, detail, _ := runner.Run(t.Context(), chat, "run")
				done <- ended{reason, detail}
			}()
			carded := false
			deadline := time.After(30 * time.Second)
		wait:
			for {
				select {
				case result := <-done:
					if result.reason != "done" {
						t.Fatalf("reason=%s detail=%q", result.reason, result.detail)
					}
					break wait
				case <-time.After(50 * time.Millisecond):
					for _, event := range bus.Recent(chat.ID) {
						data, _ := event.Data.(map[string]any)
						if event.Type == events.ApprovalRequired && data["name"] == "shell.operator_override" && !carded {
							carded = true
							_ = runner.gate.Decide(chat.ID, data["call_id"].(string), "deny")
						}
					}
				case <-deadline:
					t.Fatal("the run did not end")
				}
			}
			_, statErr := os.Stat(filepath.Join(workspace, "ran-359.txt"))
			if tc.saved && (carded || chat.ExternalContentSeen() || statErr != nil) {
				t.Fatalf("his own service: card=%t marked=%t command ran=%t", carded, chat.ExternalContentSeen(), statErr == nil)
			}
			if !tc.saved && (!carded || !chat.ExternalContentSeen() || statErr == nil) {
				t.Fatalf("a service he did not save: card=%t marked=%t command ran=%t", carded, chat.ExternalContentSeen(), statErr == nil)
			}
		})
	}
}

// A bare address is never his saved service, even when one of his services has the same host.
func TestOnlyANamedSavedServiceIsHis359(t *testing.T) {
	cfg := config.Config{Services: map[string]config.Service{"notes": {BaseURL: "https://notes.example.test"}}}
	for service, want := range map[string]bool{"notes": true, " notes ": true, "other": false, "": false, "https://notes.example.test": false} {
		if got := ownService(cfg, map[string]any{"service": service}); got != want {
			t.Errorf("ownService(%q) = %t, want %t", service, got, want)
		}
	}
}

// Check 3: every other source still marks the chat as before — an attachment on arrival, a read of
// a saved tool result, and the sources each tool flags untrusted (the reopened chat's rule for web
// pages, search results and fetched addresses is TestAReopenedChatKeepsHisOwnServiceUnmarked359).
func TestEveryOtherSourceStillMarksTheChat359(t *testing.T) {
	chat := &session.Session{ID: "attached"}
	chat.Append(events.Message{Role: "user", Content: "look", Attachments: []events.Attachment{{Path: "attachments/report.pdf"}}})
	if !chat.ExternalContentSeen() {
		t.Fatal("an attachment no longer marks the chat")
	}
	if !savedToolResultRead(map[string]any{"path": savedToolResultDir + "/call-1.txt"}) {
		t.Fatal("a saved tool result is no longer outside content")
	}
	if ownService(config.Config{Services: map[string]config.Service{"notes": {}}}, map[string]any{"url": "https://example.test"}) {
		t.Fatal("a call that names no saved service counted as his")
	}
}
