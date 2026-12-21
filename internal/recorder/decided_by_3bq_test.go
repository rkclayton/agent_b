package recorder

import (
	"slices"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/telemetry"
)

// Item 3bq: approval.wait says who answered the card, from filter.go's fixed set, and the
// field stays home until the intake admits it.
func TestApprovalWaitSaysWhoAnswered3bq(t *testing.T) {
	h := newHealth()
	at := time.Now()
	for _, decided := range []map[string]any{
		{"call_id": "a", "decision": "once"},
		{"call_id": "b", "decision": "session", "auto_allowed": true},
		{"call_id": "c", "decision": "deny", "unanswered": true},
	} {
		h.observe(events.ApprovalRequired, map[string]any{"call_id": decided["call_id"], "name": "write_file"}, at)
		h.observe(events.ApprovalDecided, decided, at)
	}
	var got []string
	for _, wait := range h.waits {
		word, _ := wait["decided_by"].(string)
		if !slices.Contains(telemetry.DecidedBy, word) {
			t.Fatalf("decided_by %q is not in the fixed set", word)
		}
		got = append(got, word)
		if _, sent := telemetry.WithoutProposed(events.ApprovalWait, wait)["decided_by"]; sent {
			t.Fatal("decided_by would leave before the intake admits it")
		}
	}
	if !slices.Equal(got, []string{"person", "skip", "policy"}) {
		t.Fatalf("decided_by %v", got)
	}
}
