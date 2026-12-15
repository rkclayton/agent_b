package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
)

// evaluationStandIn answers the tool briefs at once and the runs-at-once requests `slots` at a
// time; it reports a context window only when window > 0, and no slot count ever.
func evaluationStandIn(t *testing.T, slots, window int) *httptest.Server {
	gate := make(chan struct{}, slots)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models") {
			entry := map[string]any{"id": "fake"}
			if window > 0 {
				entry["context_length"] = window
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{entry}})
			return
		}
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Tools    []any `json:"tools"`
			Messages []struct {
				Content any `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body.Tools) != 0 {
			brief, _ := body.Messages[len(body.Messages)-1].Content.(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"tool_calls": []any{map[string]any{"id": "c", "type": "function", "function": map[string]any{"name": "inspect_workspace", "arguments": fmt.Sprintf(`{"request":%q}`, "about: "+brief)}}}}, "finish_reason": "tool_calls"}}})
			return
		}
		gate <- struct{}{}
		time.Sleep(120 * time.Millisecond)
		<-gate
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "one two three"}, "finish_reason": "stop"}}, "usage": map[string]any{"completion_tokens": 20}})
	}))
	t.Cleanup(model.Close)
	return model
}

func evaluated(t *testing.T, slots, window, typed int) (*Server, string) {
	model := evaluationStandIn(t, slots, window)
	root := t.TempDir()
	cfg := config.Defaults(root)
	connection := runnableTestConnection("evaluated")
	connection.BaseURL, connection.Model, connection.RequestTimeoutS, connection.ProbeMode = model.URL, "fake", 5, "off"
	connection.MaxConcurrent = typed
	cfg.Connections = []config.Connection{connection}
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: root}, events.NewBus())
	server.runEvaluation(context.Background(), "evaluated", cfg.Connections[0])
	return server, root
}

func recommended(t *testing.T, server *Server) map[string]any {
	recorder := httptest.NewRecorder()
	server.recommendConnection(recorder, httptest.NewRequest(http.MethodGet, "/", nil), "evaluated")
	var answer struct {
		Values map[string]any `json:"values"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	return answer.Values
}

// Item 356 checks 5, 6 and 7.
func TestEvaluateRecommendsRunsAtOnceAndTheWindow356(t *testing.T) {
	t.Run("nothing typed: the measured number is used", func(t *testing.T) {
		t.Parallel()
		server, root := evaluated(t, 4, 32768, 0)
		state := server.pageMeasurements.measurements["evaluated"]
		saved := server.ConfigSnapshot().Connections[0]
		if state.Text != "grade A" || saved.Measurement == nil || saved.Measurement.RunsAtOnce != 4 || saved.Measurement.ContextWindow != 32768 || saved.MaxConcurrent != 0 {
			t.Fatalf("state=%+v measurement=%+v typed=%d", state, saved.Measurement, saved.MaxConcurrent)
		}
		if values := recommended(t, server); values["context.n_ctx"] != float64(32768) || values["max_concurrent"] != nil {
			t.Fatalf("recommended %v", values)
		}
		// check 7: the detail is in the evaluation's log file
		body, err := os.ReadFile(evaluationLogPath(root, "evaluated"))
		if err != nil || !strings.Contains(string(body), "runs at once: measured 4") || !strings.Contains(string(body), "brief 10:") || !strings.Contains(string(body), "grade A") {
			t.Fatalf("evaluation log: %q %v", body, err)
		}
	})
	t.Run("typed 1: kept, the measured number recommended", func(t *testing.T) {
		t.Parallel()
		server, _ := evaluated(t, 4, 32768, 1)
		saved := server.ConfigSnapshot().Connections[0]
		if saved.MaxConcurrent != 1 || saved.Measurement.RunsAtOnce != 4 {
			t.Fatalf("typed=%d measurement=%+v", saved.MaxConcurrent, saved.Measurement)
		}
		if values := recommended(t, server); values["max_concurrent"] != float64(4) {
			t.Fatalf("recommended %v", values)
		}
	})
	t.Run("no window reported: none recommended", func(t *testing.T) {
		t.Parallel()
		server, _ := evaluated(t, 1, 0, 0)
		saved := server.ConfigSnapshot().Connections[0]
		if saved.Measurement.ContextWindow != 0 || saved.Measurement.RunsAtOnce != 1 {
			t.Fatalf("measurement=%+v", saved.Measurement)
		}
		if _, present := recommended(t, server)["context.n_ctx"]; present {
			t.Fatal("a window was recommended that the server never reported")
		}
	})
}
