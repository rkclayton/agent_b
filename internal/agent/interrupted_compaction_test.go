package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"harness/internal/events"
	"harness/internal/session"
)

func TestAppEndedChatStartsOnCompactedContext(t *testing.T) {
	prompt := make(chan string, 2)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"stream":true`) {
			prompt <- string(body)
			answer36n(t)(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{
			map[string]any{"message": map[string]any{"content": "DONE: previous task\nNEXT: current task\nFILES CHANGED: none\nOPEN QUESTIONS: none"}, "finish_reason": "stop"},
		}})
	}))
	defer model.Close()
	_, connection, item, scheduler := schedulerFixture(t, model.URL)
	soft, hard := .65, .95
	connection.Context.NCtx, connection.Context.ReserveOutput = 32768, 4096
	connection.Context.CompactWhenDonePct, connection.Context.CompactAtPct = &soft, hard
	item.Append(events.Message{ID: "old-user", Role: "user", Category: "history", Content: "Previous task"})
	item.Append(events.Message{ID: "old-answer", Role: "assistant", Category: "history",
		Content: "app-ended payload " + strings.Repeat("word ", 14000)})
	item.SetRun(session.RunState{Status: "idle", LastStopReason: "app_ended"})
	if _, err := scheduler.Submit(t.Context(), item.ID, "Current task"); err != nil {
		t.Fatal(err)
	}
	waitSchedulerIdle(t, scheduler, item.ID)
	select {
	case body := <-prompt:
		if strings.Contains(body, "app-ended payload") || !strings.Contains(body, "NEXT: current task") || !strings.Contains(body, "Current task") {
			t.Fatalf("first request carried old work or omitted the hand-off, bytes=%d", len(body))
		}
	default:
		t.Fatalf("first request missing: %+v", item.Snapshot().Run)
	}
}
