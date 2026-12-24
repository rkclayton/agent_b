package agent

import (
	"context"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

// Boundary-only ends a run that repeats itself; a setup that held "off" is still asked.
func TestARepeatingRunStillAsksWhereApprovalWasOff3dh(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	bus := events.NewBus()
	gate := NewGate(bus, func() config.Config { return cfg })
	chat := &session.Session{ID: "chat"}
	if decision, err := gate.WaitCycleDecision(t.Context(), chat, "run", "call", nil); err != nil || decision != "stop" {
		t.Fatalf("boundary-only: %q %v", decision, err)
	}
	cfg.Approval.AskOnRepeat = true
	stream, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan string, 1)
	go func() { decision, _ := gate.WaitCycleDecision(ctx, chat, "run", "call", nil); done <- decision }()
	select {
	case event := <-stream:
		if event.Type != events.ApprovalRequired {
			t.Fatalf("event %s", event.Type)
		}
	case <-ctx.Done():
		t.Fatal("the run was not asked about")
	}
	if err := gate.Decide(chat.ID, "call", "continue"); err != nil {
		t.Fatal(err)
	}
	if decision := <-done; decision != "continue" {
		t.Fatalf("decision %q", decision)
	}
}
