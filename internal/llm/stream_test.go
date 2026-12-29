package llm

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
)

func TestHTTPStreamOutcomes37q(t *testing.T) {
	const chunk = `{"choices":[{"delta":{"content":"café"},"finish_reason":"stop"}]}`
	for _, test := range []struct {
		name, media, body, failure string
		kind                       StreamFailureKind
	}{
		{"empty", "text/event-stream", "", "no decodable chunks", StreamEmpty},
		{"heartbeat", "text/event-stream", ": ping\n\n", "no decodable chunks", StreamEmpty},
		{"done", "text/event-stream", "data: [DONE]\n\n", "no decodable chunks", StreamEmpty},
		{"usage", "text/event-stream", "data: {\"usage\":{\"prompt_tokens\":3}}\n\ndata: [DONE]\n\n", "no decodable chunks", StreamEmpty},
		{"space", "text/event-stream", "data: " + chunk + "\n\n", "", ""},
		{"no space", "text/event-stream", "data:" + chunk + "\n\n", "", ""},
		{"BOM, CRLF, split UTF-8", "text/event-stream", "\ufeffdata:" + chunk + "\r\n\r\n", "", ""},
		{"multiline", "text/event-stream", "data: {\r\ndata: " + chunk[1:] + "\r\n\r\n", "", ""},
		{"plain error", "application/json", `{"error":{"type":"invalid_request_error","message":"fixture refused"}}`, "fixture refused", StreamRefused},
		{"context refusal", "text/event-stream", "data: {\"error\":{\"code\":\"context_length_exceeded\",\"message\":\"maximum context length is 8192 tokens\"}}\n\n", "maximum context length is 8192 tokens", StreamRefused},
		{"HTML", "text/html", "<html>fixture body</html>", "not a recognized model stream", StreamFormat},
		{"malformed JSON", "text/event-stream", "data: {not-json}\n\n", "decode chat stream chunk", StreamFormat},
		{"incomplete arguments", "text/event-stream", "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"fixture\",\"function\":{\"name\":\"read_file\",\"arguments\":\"{\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n", "incomplete tool call", StreamIncompleteCall},
		{"EOF mid-output", "text/event-stream", "data: {\"choices\":[{\"delta\":{\"content\":\"unfinished\"}}]}\n\n", "ended before completion", StreamInterrupted},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", test.media)
				if test.name == "BOM, CRLF, split UTF-8" {
					at := strings.Index(test.body, "é") + 1
					_, _ = io.WriteString(w, test.body[:at])
					w.(http.Flusher).Flush()
					_, _ = io.WriteString(w, test.body[at:])
					return
				}
				_, _ = io.WriteString(w, test.body)
			}))
			defer server.Close()
			c := New(&config.Connection{BaseURL: server.URL, RequestTimeoutS: 2})
			result, err := c.ChatStream(context.Background(), Request{}, func(Delta) {})
			if test.failure == "" {
				if err != nil || result.Content != "café" {
					t.Fatalf("content=%q, error=%v", result.Content, err)
				}
				return
			}
			if failure := StreamFailureOf(err); failure == nil || failure.Kind != test.kind ||
				failure.Status != 200 || failure.Bytes != int64(len(test.body)) ||
				!strings.Contains(err.Error(), test.failure) || len(result.ToolCalls) != 0 {
				t.Fatalf("calls=%d, failure=%+v, error=%v; want %s / %q", len(result.ToolCalls), failure, err, test.kind, test.failure)
			}
		})
	}
}

func TestStreamBoundsAndFailureRedaction37q(t *testing.T) {
	// Use heartbeats to fill the stream budget without allocating a second
	// 64 MiB body or retaining one record per event.
	width := 8 << 10
	line := ":" + strings.Repeat(" ", width-2) + "\n"
	readers := make([]io.Reader, maxStreamBytes/width+1)
	for i := range readers {
		readers[i] = strings.NewReader(line)
	}
	var frame streamFrame
	start := time.Now()
	failure := StreamFailureOf(frame.scan(io.MultiReader(readers...), func([]byte) error {
		t.Error("heartbeat was decoded as a data event")
		return nil
	}))
	if failure == nil || failure.Kind != StreamFormat || failure.Bytes != maxStreamBytes+1 || failure.Events != 0 {
		t.Fatalf("stream size limit: %+v", failure)
	}
	t.Logf("stopped at %d bytes in %s", failure.Bytes, time.Since(start))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"type":"invalid_api_key","message":"fixture refusal"},"debug":"fixture-secret"}`)
	}))
	defer server.Close()
	c := New(&config.Connection{BaseURL: server.URL, RequestTimeoutS: 2})
	_, err := c.ChatStream(context.Background(), Request{}, func(Delta) {})
	failure = StreamFailureOf(err)
	if failure == nil || failure.Kind != StreamRefused || failure.Status != 401 || failure.ProviderType != "invalid_api_key" ||
		strings.Contains(err.Error(), "fixture-secret") || strings.Contains(failure.Diagnostic(2), "fixture") {
		t.Fatalf("refusal or diagnostic is wrong: %+v", failure)
	}
}

func TestEmptyArgumentsBecomeAnObject767(t *testing.T) {
	for _, args := range []string{"", "  "} {
		c := ToolCall{ID: "c", Function: FunctionCall{Name: "run", Arguments: args}}
		if got := validateCall(&c); got != nil || c.Function.Arguments != "{}" {
			t.Fatal(got, c)
		}
	}
	c := ToolCall{ID: "c", Function: FunctionCall{Name: "run", Arguments: "  {]"}}
	f := validateCall(&c)
	if f == nil || f.CallFault.JSONKind != "syntax" || f.CallFault.Position != 4 || f.CallFault.ArgumentBytes != 4 {
		t.Fatal(f)
	}
}
