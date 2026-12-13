package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/llm"
)

func TestModelOutputTimingSeparatesGeneratedAndVisibleText(t *testing.T) {
	for _, check := range []struct {
		name, content string
		deltas        []llm.Delta
		token, text   bool
	}{
		{name: "empty"},
		{name: "role and status", deltas: []llm.Delta{{Kind: "role", Text: "assistant"}, {Kind: "progress", Text: "working"}, {Kind: "status", Text: "connected"}}},
		{name: "reasoning", deltas: []llm.Delta{{Kind: "reasoning", Text: "thinking"}}, token: true},
		{name: "tool envelope", deltas: []llm.Delta{{Kind: "tool_call", CallID: "one", Name: "read_file"}}},
		{name: "tool arguments", deltas: []llm.Delta{{Kind: "tool_call", Text: "{}"}}, token: true},
		{name: "whitespace", content: " ", deltas: []llm.Delta{{Kind: "content", Text: " "}}, token: true},
		{name: "stream text", content: "hello", deltas: []llm.Delta{{Kind: "reasoning", Text: "think"}, {Kind: "content", Text: "hello"}}, token: true, text: true},
		{name: "nonstreaming", content: "answer", text: true},
	} {
		t.Run(check.name, func(t *testing.T) {
			timing := modelOutputTiming{started: time.Now()}
			for _, delta := range check.deltas {
				timing.observe(delta)
			}
			if !timing.firstToken.IsZero() && !timing.firstText.IsZero() && timing.firstText.Before(timing.firstToken) {
				t.Fatalf("visible text was measured before the first generated token: %+v", timing)
			}
			data := map[string]any{}
			timing.appendTo(data, check.content, time.Now())
			if token, present := data["first_token_ms"]; present != check.token || (present && token.(int64) < 0) {
				t.Fatalf("token timing: %v", data)
			}
			if text, present := data["first_visible_text_ms"]; present != check.text || (present && text.(int64) < 0) {
				t.Fatalf("visible timing: %v", data)
			}
		})
	}
}

func TestModelOutputTimingDiscardsPartialFailedAttempt(t *testing.T) {
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			w.Header().Set("Content-Length", "1048576")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"failed partial\"}}]}\n\n")
			w.(http.Flusher).Flush()
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer model.Close()
	runner, chat, bus, _ := fallbackConnectionFixture(t, model.URL, model.URL, "", 0)
	chat.Append(events.Message{ID: "u1", Role: "user", Content: "go", Category: "history"})
	runner.Run(t.Context(), chat, "r1")
	var retry, response bool
	for _, event := range bus.Recent(chat.ID) {
		data, _ := event.Data.(map[string]any)
		switch event.Type {
		case events.ModelRetry:
			retry = retry || data["partial"] == true
		case events.ModelResponse:
			response = true
			if data["first_token_ms"] != nil || data["first_visible_text_ms"] != nil {
				t.Fatalf("empty retry borrowed time from a failed response: %v", data)
			}
		}
	}
	if requests.Load() < 2 || !retry || !response {
		t.Fatalf("requests=%d partial retry=%t response=%t", requests.Load(), retry, response)
	}
}
