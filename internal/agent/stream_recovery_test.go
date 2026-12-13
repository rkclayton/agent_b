package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/tools"
)

func TestStreamRecoveryKeepsCompletedEffect37q(t *testing.T) {
	for _, mode := range []string{"recovered", "exhausted and reopened", "stopped during backoff", "stopped before late response", "original deadline"} {
		t.Run(mode, func(t *testing.T) {
			var requests atomic.Int32
			var resumed atomic.Bool
			var bodiesMu sync.Mutex
			var bodies [][]byte
			inFlight := make(chan struct{})
			late := make(chan struct{})
			lateSent := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.URL.Path != "/v1/chat/completions" || !bytes.Contains(body, []byte(`"stream":true`)) {
					http.NotFound(w, r)
					return
				}
				bodiesMu.Lock()
				bodies = append(bodies, body)
				bodiesMu.Unlock()
				n := requests.Add(1)
				switch {
				case n == 1:
					writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "effect", "type": "function", "function": map[string]any{"name": "write_file", "arguments": "{}"}}}}}}})
				case resumed.Load() || (mode == "recovered" && n == 4):
					streamReply(t, w, "The fixture is complete.")
				case n == 2 || mode == "recovered" || mode == "exhausted and reopened":
					w.Header().Set("Content-Type", "text/event-stream")
					if n%2 == 0 {
						fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"discard this fragment\"}}]}\n\n")
					}
				case mode == "stopped before late response":
					close(inFlight)
					<-late
					streamReply(t, w, "late reply")
					close(lateSent)
				default:
					t.Errorf("inference contacted the provider unexpectedly on attempt %d", n)
				}
			}))
			defer server.Close()
			var releaseLate sync.Once
			defer releaseLate.Do(func() { close(late) })
			_, connection, item, scheduler := schedulerFixture(t, server.URL)
			output := filepath.Join(item.Workspace, "effect.txt")
			scheduler.runner.tools = tools.New(queueTraceTool{Tool: &retryWriteTool{}, call: func(_ context.Context) (string, error) {
				file, err := os.OpenFile(output, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
				if err != nil {
					return "", err
				}
				defer file.Close()
				_, err = io.WriteString(file, "one effect\n")
				return "effect receipt", err
			}})
			delays := []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
			if mode == "stopped during backoff" {
				delays[0] = 5 * time.Second
			}
			if mode == "original deadline" {
				connection.RequestTimeoutS = 1
				delays[0] = 2 * time.Second
			}
			scheduler.runner.modelRetryDelays = delays
			bus, unsubscribe := scheduler.bus.Subscribe()
			defer unsubscribe()
			if _, err := scheduler.Submit(t.Context(), item.ID, "Record one effect and report it."); err != nil {
				t.Fatal(err)
			}

			switch mode {
			case "stopped during backoff":
				deadline := time.After(5 * time.Second)
				waiting := true
				for waiting {
					select {
					case event := <-bus:
						waiting = event.Type != events.ModelRetry
					case <-deadline:
						t.Fatal("the model did not enter retry backoff")
					}
				}
				scheduler.Stop(item.ID, false)
			case "stopped before late response":
				select {
				case <-inFlight:
				case <-time.After(5 * time.Second):
					t.Fatal("the retry never reached the provider")
				}
				scheduler.Stop(item.ID, false)
				releaseLate.Do(func() { close(late) })
				<-lateSent
			}
			waitSchedulerIdle(t, scheduler, item.ID)
			wantCalls, wantReason := int32(4), "done"
			switch mode {
			case "exhausted and reopened":
				wantReason = "model_stream_exhausted"
			case "original deadline":
				wantCalls, wantReason = 2, "model_stream_exhausted"
			case "stopped during backoff":
				wantCalls, wantReason = 2, "aborted_mid_model"
			case "stopped before late response":
				wantCalls, wantReason = 3, "aborted_mid_model"
			}
			if run := item.Snapshot().Run; requests.Load() != wantCalls || run.LastStopReason != wantReason {
				t.Fatalf("calls=%d, stop=%q (%s), want %d / %q", requests.Load(), run.LastStopReason, run.LastStopDetail, wantCalls, wantReason)
			}
			if mode == "exhausted and reopened" {
				if err := scheduler.registry.Close(item.ID); err != nil {
					t.Fatal(err)
				}
				if err := scheduler.registry.Reopen(item.ID); err != nil {
					t.Fatal(err)
				}
				resumed.Store(true)
				if _, err := scheduler.Submit(t.Context(), item.ID, "Continue"); err != nil {
					t.Fatal(err)
				}
				waitSchedulerIdle(t, scheduler, item.ID)
				if run := item.Snapshot().Run; requests.Load() != 5 || run.LastStopReason != "done" {
					t.Fatalf("after reopen: requests=%d, run=%+v", requests.Load(), run)
				}
			}
			if written, err := os.ReadFile(output); err != nil || string(written) != "one effect\n" {
				t.Fatalf("side effect=%q, error=%v", written, err)
			}
			receipts, answers := 0, 0
			for _, msg := range item.MessagesCopy() {
				if msg.Role == "tool" && msg.Content == "effect receipt" {
					receipts++
				}
				if msg.Role == "assistant" && msg.Content == "The fixture is complete." {
					answers++
				}
				if strings.Contains(msg.Content, "discard this fragment") || strings.Contains(msg.Content, "late reply") {
					t.Fatalf("discarded output entered model history: %q", msg.Content)
				}
			}
			wantAnswers := 0
			if mode == "recovered" || mode == "exhausted and reopened" {
				wantAnswers = 1
			}
			if receipts != 1 || answers != wantAnswers {
				t.Fatalf("history has %d receipts and %d answers", receipts, answers)
			}
			bodiesMu.Lock()
			defer bodiesMu.Unlock()
			for i := 1; i < len(bodies); i++ {
				if !bytes.Contains(bodies[i], []byte("effect receipt")) {
					t.Fatalf("request %d lost the completed result", i+1)
				}
				if i < int(wantCalls) && !bytes.Equal(bodies[1], bodies[i]) {
					t.Fatalf("retry %d changed the original request", i)
				}
			}
		})
	}
}
