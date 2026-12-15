package web

// Item 380: the run outcomes the telemetry receiver admits (docs/telemetry-trace.md, model_retry
// and run.not_sent) are derived here from events the app already publishes, so no chat journal
// gains a record and no agent code learns about telemetry. Fixed words and numbers only. Every
// map is bounded; a run or message that never ends is forgotten once the bound is reached.

import (
	"time"

	"harness/internal/events"
)

const outcomeTrackerLimit = 256

type outcomeRecord struct {
	kind string
	data map[string]any
}

type outcomeTracker struct {
	retries  map[string][]string  // run -> retry causes in order, attempt 2.. at index 0..
	attempts map[string][]int     // run -> attempt number of each retry
	sent     map[string]time.Time // user message -> when it was appended
	stopping map[string]string    // session -> the reason its last run began stopping
}

func newOutcomeTracker() *outcomeTracker {
	return &outcomeTracker{retries: map[string][]string{}, attempts: map[string][]int{}, sent: map[string]time.Time{}, stopping: map[string]string{}}
}

// retryCause maps the run's retry class to the document's four words; anything else (a capacity
// wait, an attachment resend) is not a transport retry and is not counted.
func retryCause(class string) string {
	switch class {
	case "dial":
		return "dial"
	case "connected":
		return "headers"
	case "stream", "stream_interrupted", "stream_empty":
		return "read"
	case "server_unavailable":
		return "server_transient"
	}
	return ""
}

func whole(value any) (int, bool) {
	switch number := value.(type) {
	case int:
		return number, true
	case int64:
		return int(number), true
	case float64:
		return int(number), true
	}
	return 0, false
}

func boundedForget[V any](items map[string]V) {
	if len(items) >= outcomeTrackerLimit {
		clear(items)
	}
}

func (t *outcomeTracker) observe(event events.Event, data map[string]any, now time.Time) []outcomeRecord {
	switch event.Type {
	case events.ModelRetry:
		cause := retryCause(stringField(data, "class"))
		attempt, ok := whole(data["attempt"])
		if data["reason"] != "model_connection" || cause == "" || !ok || attempt < 2 || attempt > 4 || event.RunID == "" {
			return nil
		}
		if _, known := t.retries[event.RunID]; !known {
			boundedForget(t.retries)
			boundedForget(t.attempts)
		}
		if len(t.retries[event.RunID]) < 8 {
			t.retries[event.RunID] = append(t.retries[event.RunID], cause)
			t.attempts[event.RunID] = append(t.attempts[event.RunID], attempt)
		}
	case events.RunStopping:
		boundedForget(t.stopping)
		t.stopping[event.SessionID] = stringField(data, "reason")
	case events.RunStopped:
		causes, attempts := t.retries[event.RunID], t.attempts[event.RunID]
		delete(t.retries, event.RunID)
		delete(t.attempts, event.RunID)
		answered := stringField(data, "reason") == "done"
		var out []outcomeRecord
		for index, cause := range causes {
			out = append(out, outcomeRecord{events.ModelRetryOutcome, map[string]any{"cause": cause, "attempt": attempts[index], "answered": answered}})
		}
		if stringField(data, "reason") == "model_unreachable" {
			t.stopping[event.SessionID] = "model failure"
		}
		return out
	case events.MessageAppended:
		var id, role string
		switch message := data["message"].(type) {
		case events.Message:
			id, role = message.ID, message.Role
		case map[string]any:
			id, role = stringField(message, "id"), stringField(message, "role")
		}
		if id != "" && role == "user" {
			if _, known := t.sent[id]; !known {
				boundedForget(t.sent)
				t.sent[id] = now
			}
		}
	case events.MessageRemoved:
		// a queued message is removed and appended again when it is delivered; only a return to
		// the composer ends its wait
		id := stringField(data, "id")
		since, known := t.sent[id]
		if !known || stringField(data, "reason") != "returned_to_composer" {
			return nil
		}
		delete(t.sent, id)
		cause := "user_canceled"
		if t.stopping[event.SessionID] == "model failure" {
			cause = "model_unavailable"
		}
		waited := int64(now.Sub(since) / time.Second)
		waited = max(0, min(waited, 2147483647))
		return []outcomeRecord{{events.RunNotSent, map[string]any{"cause": cause, "waited_seconds": waited}}}
	}
	return nil
}

func stringField(data map[string]any, key string) string {
	value, _ := data[key].(string)
	return value
}
