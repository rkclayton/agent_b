package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

func TestPhoneLineAsksTheChatsOwnModel3cm(t *testing.T) {
	var asked string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		asked = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"Finished the export"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	chat := &session.Session{ID: "s", ConnectionID: "own", ToolsEnabled: map[string]bool{}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	chat.Append(events.Message{Role: "user", Content: "export the table"})
	chat.Append(events.Message{Role: "assistant", Content: "The export is written."})
	wanted := ""
	runner := NewRunner(events.NewBus(), nil, nil, func(id string) (*config.Connection, bool) {
		wanted = id
		return &config.Connection{BaseURL: server.URL, Model: "stand-in"}, true
	}, nil)
	line, err := runner.PhoneLine(context.Background(), chat, "Finished.")
	if err != nil || line != "Finished the export" || wanted != "own" {
		t.Fatalf("line=%q connection=%q err=%v", line, wanted, err)
	}
	for _, want := range []string{"export the table", "The export is written.", "At most 80 characters"} {
		if !strings.Contains(asked, want) {
			t.Fatalf("the request lacks %q: %s", want, asked)
		}
	}
}
