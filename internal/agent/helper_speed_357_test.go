package agent

import (
	"strings"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

// Item 357 check 9: a helper streaming at a known rate reads within 10% of it, measured the way
// the main run's speed is (3.6 characters a token since the answer's first character).
func TestAHelperReportsItsOwnSpeed357(t *testing.T) {
	bus := events.NewBus()
	stream, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	x := &runState{r: &Runner{bus: bus}, s: &session.Session{ID: "helper", ParentSessionID: "chat"}, runID: "r", turn: 2}
	x.helperAnswerBegins()
	start := time.Now()
	// 72 characters every 100 ms = 20 tokens every 100 ms = 200 tok/s, for five seconds
	for tick := range 50 {
		x.helperDelta(strings.Repeat("a", 72), start.Add(time.Duration(tick)*100*time.Millisecond))
	}
	var last map[string]any
	published := 0
	for len(stream) > 0 {
		event := <-stream
		if event.Type == events.DelegatedUsage && event.SessionID == "chat" {
			last, _ = event.Data.(map[string]any)
			published++
		}
	}
	if last == nil || last["child_id"] != "helper" || last["status"] != "running" {
		t.Fatalf("no helper speed on the parent: %v", last)
	}
	rate := last["rate"].(int)
	if rate < 180 || rate > 220 {
		t.Fatalf("speed %d tok/s for a 200 tok/s stream", rate)
	}
	if published > 11 {
		t.Fatalf("%d speed events in five seconds", published)
	}
	// a finished helper: total tokens and the average over its writing time
	if tokens, average := helperTotals([]tools.DelegateStep{{OutputTokens: 300, OutputMS: 2000}, {OutputTokens: 100, OutputMS: 2000}}); tokens != 400 || average != 100 {
		t.Fatalf("totals %d tokens %d tok/s", tokens, average)
	}
	// the main run publishes nothing here
	main := &runState{r: &Runner{bus: bus}, s: &session.Session{ID: "chat"}, runID: "r"}
	main.helperDelta("text", time.Now())
	if len(stream) != 0 {
		t.Fatal("a chat that is not a helper published helper speed")
	}
}
