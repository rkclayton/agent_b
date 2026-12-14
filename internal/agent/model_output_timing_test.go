package agent

import (
	"fmt"
	"io"
	"net"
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
			result := timing.result(check.content, time.Now())
			if present := result != nil && result.FirstTokenMS >= 0; present != check.token {
				t.Fatalf("token timing: %+v", result)
			}
			if present := result != nil && result.FirstVisibleTextMS >= 0; present != check.text {
				t.Fatalf("visible timing: %+v", result)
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
			if event.ModelTiming != nil {
				t.Fatalf("empty retry borrowed time from a failed response: %+v", event.ModelTiming)
			}
		}
	}
	if requests.Load() < 2 || !retry || !response {
		t.Fatalf("requests=%d partial retry=%t response=%t", requests.Load(), retry, response)
	}
}

// Item 381: a connection that is dropped before any byte comes back is retried, and the retry
// record says what ended the attempt and how long it waited.
func TestARetrySaysWhatEndedTheAttempt381(t *testing.T) {
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if requests.Add(1) == 1 {
			time.Sleep(300 * time.Millisecond)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				if tcp, ok := conn.(*net.TCPConn); ok {
					_ = tcp.SetLinger(0)
				}
				_ = conn.Close()
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer model.Close()
	runner, chat, bus, _ := fallbackConnectionFixture(t, model.URL, model.URL, "", 0)
	chat.Append(events.Message{ID: "u1", Role: "user", Content: "hello", Category: "history"})
	runner.Run(t.Context(), chat, "r1")
	var retry map[string]any
	for _, event := range bus.Recent(chat.ID) {
		if data, _ := event.Data.(map[string]any); event.Type == events.ModelRetry && data["reason"] == "model_connection" {
			retry = data
		}
	}
	if requests.Load() != 2 || retry == nil {
		t.Fatalf("requests=%d retry=%v", requests.Load(), retry)
	}
	if cause := retry["cause"]; cause != "reset" && cause != "closed" {
		t.Fatalf("cause %v", cause)
	}
	if waited, _ := retry["waited_ms"].(int64); waited < 250 {
		t.Fatalf("waited_ms %v", retry["waited_ms"])
	}
	if _, ok := retry["reused_connection"].(bool); !ok {
		t.Fatalf("no reused_connection: %v", retry)
	}
}
