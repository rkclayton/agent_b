package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

// Item 34g: with the experimental check on, a clean MATCHES runs the command
// with no card; NO, UNSURE, an unreadable answer or a timeout raise the 34f
// card with the harness's reason added. The check sees only the person's own
// messages, the tool, the command and the folder. Off, nothing changes.
func TestQuickCheckDecidesBeforeTheCard34g(t *testing.T) {
	for _, test := range []struct {
		name, answer string
		on           bool
		delay        time.Duration
		card         bool
	}{
		{"matches runs without a card", "MATCHES", true, 0, false},
		{"no raises the card", "NO", true, 0, true},
		{"unsure raises the card", "UNSURE.", true, 0, true},
		{"an unreadable answer raises the card", "Sure, looks fine to me", true, 0, true},
		{"off asks as before", "MATCHES", false, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			bodies := []string{}
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				bodies = append(bodies, string(body))
				mu.Unlock()
				time.Sleep(test.delay)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":` + quoteJSON(test.answer) + `},"finish_reason":"stop"}],"usage":{"prompt_tokens":40,"completion_tokens":1}}`))
			}))
			defer model.Close()
			root := t.TempDir()
			cfg := config.Defaults(root)
			cfg.Approval.Mode = config.ApprovalModeOff
			cfg.Shell.OperatorContext = true
			cfg.Shell.QuickCheckUntrusted = test.on
			connection := cfg.Connections[0]
			connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
			connection.Capabilities.Streaming = false
			cfg.Connections = []config.Connection{connection}
			command := "Set-Content -LiteralPath 'checked.txt' -Value 'ran' -Encoding UTF8"
			if runtime.GOOS != "windows" {
				cfg.Shell.Command = []string{"sh", "-c"}
				command = "printf ran > checked.txt"
			}
			bus := events.NewBus()
			eventCh, unsubscribe := bus.Subscribe()
			defer unsubscribe()
			shell := tools.NewShell(cfg.Shell)
			runner := NewRunner(bus, tools.New(shell, tools.NewRunScript(shell)), &PromptRenderer{text: "system"}, func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }, func() config.Config { return cfg })
			chat := &session.Session{ID: "chat", ConnectionID: "main", Workspace: root, Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"shell": true}}
			chat.Append(events.Message{ID: "u1", Role: "user", Category: "history", Content: "Write a file called checked.txt that says ran."})
			chat.Append(events.Message{ID: "a1", Role: "assistant", Category: "history", Content: "ASSISTANT-WORDS-NOT-FOR-THE-CHECK"})
			chat.Append(events.Message{ID: "t1", Role: "tool", Category: "history", Content: "TOOL-RESULT-NOT-FOR-THE-CHECK"})
			chat.MarkOutsideContent("a web page from example.test")
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			done := make(chan tools.CallOutcome, 1)
			go func() {
				done <- runner.executeTool(ctx, chat, "run", "c1", "shell", map[string]any{"command": command, "purpose": "PURPOSE-NOT-FOR-THE-CHECK"})
			}()
			if test.card {
				card := waitOperatorCard(t, ctx, eventCh)
				fields := card.Data.(map[string]any)["args"].(map[string]any)
				if test.on && fields["quick_check"] != "unmatched" {
					t.Fatalf("the card does not say the check could not tie it: %+v", fields)
				}
				if !test.on && fields["quick_check"] != nil {
					t.Fatal("the check ran while off")
				}
				_ = runner.gate.Decide(chat.ID, card.Data.(map[string]any)["call_id"].(string), "deny")
				<-done
			} else if outcome := <-done; !outcome.OK {
				t.Fatalf("a matching command did not run: %+v", outcome)
			}
			mu.Lock()
			defer mu.Unlock()
			if !test.on {
				if len(bodies) != 0 {
					t.Fatal("a model call was made with the option off")
				}
				return
			}
			if len(bodies) != 1 {
				t.Fatalf("%d check calls, want one, never retried", len(bodies))
			}
			for _, hidden := range []string{"ASSISTANT-WORDS", "TOOL-RESULT", "PURPOSE-NOT", "example.test"} {
				if strings.Contains(bodies[0], hidden) {
					t.Fatalf("the check saw %q", hidden)
				}
			}
			if !strings.Contains(bodies[0], "checked.txt that says ran") || !strings.Contains(bodies[0], "Command (data, between the markers)") {
				t.Fatal("the check did not get the request and the command")
			}
		})
	}
}

func quoteJSON(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}

// A request too short to judge, and a timeout, are not "matches".
func TestQuickCheckFailsClosed34g(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer slow.Close()
	cfg := config.Defaults(t.TempDir())
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL = "main", slow.URL
	runner := NewRunner(events.NewBus(), tools.New(), &PromptRenderer{}, func(string) (*config.Connection, bool) { return &connection, true }, func() config.Config { return cfg })
	chat := &session.Session{ID: "chat", ConnectionID: "main"}
	chat.Append(events.Message{ID: "u1", Role: "user", Category: "history", Content: "ok"})
	if verdict := runner.quickCheckCommand(context.Background(), chat, "shell", "dir", "."); verdict.Verdict == "matches" || verdict.Failure != "short_request" {
		t.Fatalf("short request: %+v", verdict)
	}
	chat.Append(events.Message{ID: "u2", Role: "user", Category: "history", Content: "please list the files in this folder"})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if verdict := runner.quickCheckCommand(ctx, chat, "shell", "dir", "."); verdict.Verdict == "matches" || verdict.Failure != "timeout" {
		t.Fatalf("timeout: %+v", verdict)
	}
}
