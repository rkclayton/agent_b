package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

// Item 3dc: a confirmation code the model typed is read back as typed on the next turn, in
// the record and in the events; a stored credential and a typed key are in none of them, and
// a model that repeats its saved call to the letter sends no stand-in for the key.
func TestATypedCodeIsKeptAndCredentialsAreHidden3dc(t *testing.T) {
	const code, bearer, typedKey = "abc123", "stored-bearer-3dc", "typed-key-3dc"
	t.Setenv("AGENTB_TEST_3DC", bearer)
	var mu sync.Mutex
	var sent []http.Header
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sent = append(sent, r.Header.Clone())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"code": r.Header.Get("X-Retirement-Confirmation"), "tag": r.Header.Get("If-Match"), "auth": r.Header.Get("Authorization"), "key": r.Header.Get("X-Api-Key")})
	}))
	t.Cleanup(service.Close)

	var requests []string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, string(body))
		arguments := `{"service":"depot","method":"DELETE","path":"items/1","headers":{"If-Match":"v7","X-Retirement-Confirmation":"abc123","X-Api-Key":"typed-key-3dc"}}`
		switch len(requests) {
		case 1:
		case 2: // the saved call, copied to the letter
			var request struct {
				Messages []struct {
					ToolCalls []struct {
						Function struct{ Arguments string } `json:"function"`
					} `json:"tool_calls"`
				} `json:"messages"`
			}
			if err := json.Unmarshal(body, &request); err != nil {
				t.Error(err)
			}
			for _, message := range request.Messages {
				for _, call := range message.ToolCalls {
					arguments = call.Function.Arguments
				}
			}
		default:
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 1}})
			return
		}
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call-" + string(rune('0'+len(requests))), "type": "function", "function": map[string]any{"name": "call_service", "arguments": arguments}}}}, "finish_reason": "tool_calls"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
	}))
	t.Cleanup(model.Close)

	workspace := t.TempDir()
	cfg := config.Defaults(workspace)
	cfg.Context.Accounting, cfg.Approval.Mode = "estimated", config.ApprovalModeBoundaryOnly
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
	connection.Capabilities.NCtx, connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = 32768, true, true
	connection.Context.NCtx, connection.Context.ReserveOutput = 32768, 2048
	cfg.Connections = []config.Connection{connection}
	cfg.Services = map[string]config.Service{"depot": {Kind: "http", BaseURL: service.URL, Auth: "static_bearer:AGENTB_TEST_3DC", AllowedMethods: []string{"DELETE"}, AllowedHeaders: []string{"X-Retirement-Confirmation", "X-Api-Key"}, TimeoutS: 5, MaxBodyKB: 64}}
	callService := tools.NewCallService(cfg.Services)
	callService.SetHTTPClientForTest(service.Client())
	bus := newCapturedBus()
	runner := NewRunner(bus.Bus, tools.New(callService), &PromptRenderer{text: "system"}, func(string) (*config.Connection, bool) { return &connection, true }, func() config.Config { return cfg })
	chat := &session.Session{ID: "chat", ConnectionID: "main", Workspace: workspace, Runnable: true, ToolsEnabled: map[string]bool{"call_service": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	chat.Append(events.Message{ID: "task", Role: "user", Category: "history", Content: "retire item 1"})
	if reason, detail, _ := runner.Run(t.Context(), chat, "run"); reason != "done" {
		t.Fatalf("reason=%s detail=%q", reason, detail)
	}

	if len(sent) != 2 || len(requests) != 3 {
		t.Fatalf("the service was called %d times and the model %d times", len(sent), len(requests))
	}
	if sent[0].Get("X-Retirement-Confirmation") != code || sent[0].Get("X-Api-Key") != typedKey || sent[0].Get("Authorization") != "Bearer "+bearer {
		t.Fatalf("first request=%v", sent[0])
	}
	if sent[1].Get("X-Retirement-Confirmation") != code || sent[1].Values("X-Api-Key") != nil {
		t.Fatalf("the repeated call sent code=%q key=%q", sent[1].Get("X-Retirement-Confirmation"), sent[1].Values("X-Api-Key"))
	}
	recorded, _ := json.Marshal(bus.Recent(chat.ID))
	history, _ := json.Marshal(chat.Snapshot())
	for where, text := range map[string]string{"what the model read": requests[1], "the events": string(recorded), "the chat": string(history)} {
		if !strings.Contains(text, code) {
			t.Errorf("%s: the code is missing", where)
		}
		if strings.Contains(text, bearer) || strings.Contains(text, typedKey) {
			t.Errorf("%s: a credential is shown", where)
		}
	}
	if !strings.Contains(requests[1], "X-Api-Key was typed in this call, and its value is not shown here") || !strings.Contains(requests[1], "v7") {
		t.Errorf("the model's saved call does not say the key was hidden, or the reply lost its If-Match value: %s", requests[1])
	}
	raws := 0
	for _, event := range bus.Recent(chat.ID) {
		if raw, _ := event.Raw.(string); strings.Contains(raw, bearer) || strings.Contains(raw, typedKey) {
			t.Errorf("the raw %s shows a credential", event.Type)
		}
		raws++
	}
	if raws == 0 {
		t.Error("no event was recorded")
	}
}
