package agent

import (
	"encoding/json"
	"fmt"
	"harness/internal/events"
	"harness/internal/session"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestStopWithDraftAnswersBeforeStuckToolYields761(t *testing.T) {
	_, _, item, s := schedulerFixture(t, "http://127.0.0.1:1")
	item.SetRun(session.RunState{Status: "running", RunID: "r"})
	s.runner.beginFlight(item.ID, "r")
	s.runner.setFlightTool(item.ID, "r", 1, events.ToolCall{Name: "shell"}, nil)
	canceled := false
	s.active[item.ID] = &activeRun{cancel: func() { canceled = true }, runID: "r", done: make(chan struct{})}
	start := time.Now()
	for range 2 {
		stopped, draft := s.StopWithDraft(item.ID, false)
		if !canceled || len(stopped) != 1 || draft != nil || time.Since(start) >= time.Second || !s.Active(item.ID) {
			t.Fatal(stopped, draft, time.Since(start))
		}
	}
	t.Log("stop returned", time.Since(start))
	for s.Active(item.ID) && time.Since(start) < cancellationBound+time.Second {
		time.Sleep(time.Millisecond * 10)
	}
	if item.Snapshot().Run.LastStopReason != "aborted_mid_tool" || s.Active(item.ID) {
		t.Fatal(item.Snapshot().Run)
	}
}

func TestNullAndReasoningOnlyChatTitles761(t *testing.T) {
	for _, msg := range []string{`{"content":null}`, `{"content":"","reasoning_content":"private"}`} {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Max int `json:"max_tokens"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			if calls.Add(1) == 1 {
				fmt.Fprintf(w, `{"choices":[{"message":%s,"finish_reason":"stop"}]}`, msg)
				return
			}
			if req.Max <= chatNameTokens {
				t.Error(req.Max)
			}
			fmt.Fprint(w, `{"choices":[{"message":{"content":"Garden notes"},"finish_reason":"stop"}]}`)
		}))
		_, conn, item, s := schedulerFixture(t, server.URL)
		item.Label = ""
		s.runner.SetSessionRenamer(s.registry.RenameBy)
		s.runner.nameAfterReply(t.Context(), item, "r", conn.ID, "Sort garden notes", "Sorted.")
		server.Close()
		if calls.Load() != 2 || item.Snapshot().Label != "Garden notes" {
			t.Fatal(calls.Load(), item.Snapshot().Label)
		}
	}
}
