package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"harness/internal/events"
)

func TestCondensingFactInSentPrompt(t *testing.T) {
	const fact = "When this chat grows large, agent_b automatically condenses older work so the run can continue. It keeps the current task, tracks open tasks separately and retains recent work as space allows. Large work can start at any point."
	prompt, err := LoadTemplate("../../prompts/system.md")
	if err != nil {
		t.Fatal(err)
	}
	if err = prompt.LoadDelegate("../../prompts/delegate.md"); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"b", "e"} {
		t.Run(role, func(t *testing.T) {
			sent := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Messages []struct{ Role, Content string }
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				var text string
				for _, msg := range request.Messages {
					if msg.Role == "system" {
						text += msg.Content
					}
				}
				select {
				case sent <- text:
				default:
					t.Error("unexpected additional request")
				}
				streamReply(t, w, "Done")
			}))
			defer server.Close()
			runner, item, _, _ := fallbackConnectionFixture(t, server.URL, "", "", 32768)
			runner.prompt = prompt
			item.Role = role
			item.Append(events.Message{ID: "start", Role: "user", Content: "Review the fixture.", Category: "history"})
			if reason, detail, _ := runner.Run(t.Context(), item, "run"); reason != "done" {
				t.Fatalf("%s %s", reason, detail)
			}
			select {
			case text := <-sent:
				if strings.Count(text, fact) != 1 || strings.ContainsAny(fact, "0123456789") {
					t.Fatal("expected one count-free fact in the transmitted system prompt")
				}
				if strings.Contains(text, "sub-task worker") != (role == "e") {
					t.Fatal("wrong template")
				}
				t.Logf("estimated system tokens before=%d after=%d", estimatedTokenCount(strings.Replace(text, fact+"\n", "", 1)), estimatedTokenCount(text))
			default:
				t.Fatal("missing request")
			}
		})
	}
}
