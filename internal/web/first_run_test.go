package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
)

// streamingModel is a stand-in model server: it lists one model, streams its
// answers a piece at a time and calls the offered tool.
func streamingModel(t *testing.T, key string, piece time.Duration) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key != "" && r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"stand-in","context_length":32768}]}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Stream bool  `json:"stream"`
			Tools  []any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			for range 20 {
				time.Sleep(piece)
				_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"content":"word "}}]}` + "\n\n"))
				w.(http.Flusher).Flush()
			}
			_, _ = w.Write([]byte(`data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1500,"completion_tokens":20}}` + "\n\ndata: [DONE]\n\n"))
			return
		}
		message := map[string]any{"content": "OK"}
		if len(body.Tools) > 0 {
			message = map[string]any{"tool_calls": []any{map[string]any{"id": "c", "type": "function", "function": map[string]any{"name": "inspect_workspace", "arguments": `{"request":"x"}`}}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": message, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5}})
	}))
	t.Cleanup(func() { server.CloseClientConnections(); server.Close() })
	return server
}

func firstRunServer(t *testing.T, address string) (*Server, config.Connection) {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults(root)
	connection := runnableTestConnection("local")
	connection.BaseURL, connection.Model, connection.RequestTimeoutS, connection.ProbeMode = address+"/v1", "stand-in", 5, "off"
	cfg.Connections = []config.Connection{connection}
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: root}, events.NewBus())
	return server, cfg.Connections[0]
}

func TestALocalModelEndsOnAScoreFromFiveMeasurements3cx(t *testing.T) {
	server, connection := firstRunServer(t, streamingModel(t, "", 20*time.Millisecond).URL)
	server.memoryLeft = func(context.Context, int) (int64, error) { return 3 << 30, nil }
	server.runEvaluation(context.Background(), "local", connection)
	result := server.pageMeasurements.measurements["local"].Result
	if result == nil || result.Score == nil || !result.Scored {
		t.Fatalf("no score: %+v", server.pageMeasurements.measurements["local"])
	}
	facts := result.Score.Facts
	if facts.TokensPerSecond < 5 || facts.TokensPerSecond > 60 || facts.FirstAnswerMS < 15 || facts.ToolCalls != 10 || facts.MemoryLeftBytes != 3<<30 || facts.ContextTokens <= 0 || facts.PromptTokens != 1500 {
		t.Fatalf("facts: %+v", facts)
	}
	if result.Score.Score < 1 || result.Score.Score > 100 || result.Score.Line == "" {
		t.Fatalf("score: %+v", result.Score)
	}
}

func TestAMeasurementThatIsMissingGivesNoScore3cx(t *testing.T) {
	server, connection := firstRunServer(t, streamingModel(t, "", time.Millisecond).URL)
	server.memoryLeft = func(context.Context, int) (int64, error) { return -1, fmt.Errorf("unknown") }
	server.runEvaluation(context.Background(), "local", connection)
	result := server.pageMeasurements.measurements["local"].Result
	if result == nil || result.Score == nil || result.Scored || result.Score.Score != 0 || result.NoScore == "" || result.Score.Facts.TokensPerSecond <= 0 {
		t.Fatalf("a score was claimed without the memory: %+v", result)
	}
}

func TestAnAddressIsFoundHoweverItIsTyped3cx(t *testing.T) {
	model := streamingModel(t, "", 0)
	host := strings.TrimPrefix(model.URL, "http://")
	for _, typed := range []string{host, " " + model.URL + "/ ", "http:/" + host, model.URL + "/v1/chat/completions", model.URL + "/v1/models"} {
		found := findModelServer(context.Background(), typed, "")
		if len(found.Models) != 1 || found.Models[0] != "stand-in" || found.Failure != "" || !strings.HasPrefix(found.BaseURL, model.URL) {
			t.Errorf("%q gave %+v", typed, found)
		}
	}
	locked := streamingModel(t, "fixture-key", 0)
	if found := findModelServer(context.Background(), locked.URL, ""); !found.NeedsKey || found.Failure != "auth" || len(found.Models) != 0 {
		t.Errorf("a server that wants a key gave %+v", found)
	}
	if found := findModelServer(context.Background(), locked.URL, "fixture-key"); found.NeedsKey || len(found.Models) != 1 {
		t.Errorf("with the key it gave %+v", found)
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	address := gone.URL
	gone.Close()
	if found := findModelServer(context.Background(), address, ""); found.Failure == "" || len(found.Tried) == 0 {
		t.Errorf("a dead address gave %+v", found)
	}
}

func TestAFirstRunStepSendsOnlyListedWords3cx(t *testing.T) {
	two, yes := 2, true
	good := firstRunStep{Step: "detect", Outcome: "done", MS: 900, Way: "this_pc_detect", Found: &two, Key: &yes}.event()
	if fmt.Sprint(good) != "map[found:2 ms:900 outcome:done step:detect way:this_pc_detect]" {
		t.Fatalf("detect: %v", good)
	}
	failed := firstRunStep{Step: "address", Outcome: "failed", MS: 1, Way: "remote", Failure: "C:\\secret"}.event()
	if failed["failure_class"] != "other" {
		t.Fatalf("an unlisted failure went through: %v", failed)
	}
	for _, bad := range []firstRunStep{{Step: "address", Outcome: "done"}, {Step: "nonsense", Outcome: "done"}, {Step: "opened", Outcome: "maybe"}, {Step: "opened", Outcome: "done", MS: -1}} {
		if bad.event() != nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if (firstRunStep{Step: "way_chosen", Outcome: "left"}).event() == nil || (firstRunStep{Step: "opened", Outcome: "done"}).event() == nil {
		t.Error("a step that has no way yet was refused")
	}
}
