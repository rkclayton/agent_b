package web

import (
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"testing"
	"time"

	"harness/internal/events"
)

// documentVector reads the first `vector:<kind>` block of docs/telemetry-trace.md.
func documentVector(t *testing.T, kind string) map[string]any {
	t.Helper()
	doc, err := os.ReadFile("../../docs/telemetry-trace.md")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile("(?s)```json vector:" + regexp.QuoteMeta(kind) + "\r?\n(.*?)```").FindSubmatch(doc)
	if match == nil {
		t.Fatalf("no vector for %s", kind)
	}
	var vector map[string]any
	if err := json.Unmarshal(match[1], &vector); err != nil {
		t.Fatal(err)
	}
	delete(vector, "type")
	delete(vector, "at")
	return vector
}

func sameFields(t *testing.T, kind string, got map[string]any) {
	t.Helper()
	want := slices.Sorted(maps.Keys(documentVector(t, kind)))
	if have := slices.Sorted(maps.Keys(got)); !slices.Equal(have, want) {
		t.Fatalf("%s carries %v; the document's vector carries %v", kind, have, want)
	}
}

// Item 380: the digest's RUN OUTCOMES reads model_retry, run.not_sent and credential.setup. They
// are derived from the app's own events, with the document's fields and words only.
func TestRunOutcomesFollowTheDocument380(t *testing.T) {
	tracker := newOutcomeTracker()
	now := time.Now()
	retry := func(run, class string, attempt int) events.Event {
		return events.Event{Type: events.ModelRetry, SessionID: "s1", RunID: run, Data: map[string]any{"reason": "model_connection", "class": class, "attempt": attempt}}
	}
	feed := func(event events.Event) []outcomeRecord {
		data, _ := event.Data.(map[string]any)
		return tracker.observe(event, data, now)
	}
	for _, event := range []events.Event{retry("r1", "dial", 2), retry("r1", "stream_interrupted", 3), retry("r1", "capacity", 2),
		{Type: events.ModelRetry, SessionID: "s1", RunID: "r1", Data: map[string]any{"reason": "attachment_as_text", "attempt": 1}}} {
		if out := feed(event); out != nil {
			t.Fatalf("a retry was sent before its run ended: %v", out)
		}
	}
	out := feed(events.Event{Type: events.RunStopped, SessionID: "s1", RunID: "r1", Data: map[string]any{"reason": "done"}})
	if len(out) != 2 || out[0].data["cause"] != "dial" || out[1].data["cause"] != "read" || out[1].data["attempt"] != 3 || out[0].data["answered"] != true {
		t.Fatalf("model_retry records: %+v", out)
	}
	for _, record := range out {
		if record.kind != events.ModelRetryOutcome {
			t.Fatalf("kind %s", record.kind)
		}
		sameFields(t, record.kind, record.data)
	}
	feed(retry("r2", "server_unavailable", 2))
	if out := feed(events.Event{Type: events.RunStopped, SessionID: "s1", RunID: "r2", Data: map[string]any{"reason": "aborted_mid_model"}}); len(out) != 1 || out[0].data["cause"] != "server_transient" || out[0].data["answered"] != false {
		t.Fatalf("an unanswered retry: %+v", out)
	}

	// input returned to the composer: by the person, and after the model failed
	appended := func(id string) events.Event {
		return events.Event{Type: events.MessageAppended, SessionID: "s1", Data: map[string]any{"message": events.Message{ID: id, Role: "user"}}}
	}
	feed(appended("m1"))
	feed(events.Event{Type: events.MessageRemoved, SessionID: "s1", Data: map[string]any{"id": "m1", "reason": "queued_delivery"}})
	feed(appended("m1"))
	now = now.Add(20 * time.Second)
	feed(events.Event{Type: events.RunStopping, SessionID: "s1", Data: map[string]any{"reason": "user_stop"}})
	out = feed(events.Event{Type: events.MessageRemoved, SessionID: "s1", Data: map[string]any{"id": "m1", "reason": "returned_to_composer"}})
	if len(out) != 1 || out[0].kind != events.RunNotSent || out[0].data["cause"] != "user_canceled" || out[0].data["waited_seconds"] != int64(20) {
		t.Fatalf("run.not_sent: %+v", out)
	}
	sameFields(t, out[0].kind, out[0].data)
	feed(appended("m2"))
	feed(events.Event{Type: events.RunStopping, SessionID: "s1", Data: map[string]any{"reason": "model failure"}})
	if out := feed(events.Event{Type: events.MessageRemoved, SessionID: "s1", Data: map[string]any{"id": "m2", "reason": "returned_to_composer"}}); len(out) != 1 || out[0].data["cause"] != "model_unavailable" {
		t.Fatalf("model failure: %+v", out)
	}

	// credential setups: the document's words for each answer
	for _, c := range []struct {
		kind      string
		microsoft bool
		status    int
		provider  string
		outcome   string
		class     string
	}{
		{"sign_in", true, http.StatusOK, "microsoft", "completed", "none"},
		{"sign_in", false, http.StatusBadRequest, "google", "failed", "refused"},
		{"key", false, http.StatusBadRequest, "none", "failed", "invalid_input"},
		{"login", false, http.StatusInternalServerError, "none", "failed", "storage"},
	} {
		record := credentialSetupRecord(c.kind, c.microsoft, c.status, 7*time.Second)
		if record["provider"] != c.provider || record["outcome"] != c.outcome || record["failure_class"] != c.class || record["elapsed_seconds"] != int64(7) {
			t.Fatalf("%+v gave %v", c, record)
		}
		sameFields(t, events.CredentialSetup, record)
	}

	// bounded: a flood of runs that never stop forgets rather than grows
	for index := range 5000 {
		feed(retry("open-"+string(rune('a'+index%26))+time.Duration(index).String(), "dial", 2))
		feed(appended("never-" + time.Duration(index).String()))
	}
	if len(tracker.retries) > outcomeTrackerLimit || len(tracker.sent) > outcomeTrackerLimit {
		t.Fatalf("tracker grew to %d runs and %d messages", len(tracker.retries), len(tracker.sent))
	}
}
