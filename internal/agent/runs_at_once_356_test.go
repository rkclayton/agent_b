package agent

import (
	"context"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/tools"
)

// Item 356 W0 (3) and check 5: two helpers issued together. With no typed runs at once and a
// server that reports none, the second waits in acquireDelegate for the first; after Evaluate
// measured four, both enter at once; a typed 1 still wins over the measurement.
func TestTwoHelpersRunAtOnceAfterEvaluate356(t *testing.T) {
	secondEnters := func(typed, measured int) bool {
		cfg := config.Defaults(t.TempDir())
		cfg.Connections[0].MaxConcurrent = typed
		if measured > 0 {
			cfg.Connections[0].Measurement = &config.Measurement{RunsAtOnce: measured}
		}
		runner := NewRunner(events.NewBus(), tools.New(), &PromptRenderer{}, func(string) (*config.Connection, bool) { return &cfg.Connections[0], true }, func() config.Config { return cfg })
		first, err := runner.acquireDelegate(context.Background(), "chat", "run", cfg.Connections[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { first() }()
		entered := make(chan func(), 1)
		go func() {
			if second, err := runner.acquireDelegate(context.Background(), "chat", "run", cfg.Connections[0].ID); err == nil {
				entered <- second
			}
		}()
		select {
		case second := <-entered:
			second()
			return true
		case <-time.After(100 * time.Millisecond):
			first()
			if second := <-entered; second != nil {
				second()
			}
			first = func() {}
			return false
		}
	}
	if secondEnters(0, 0) {
		t.Fatal("W0: with nothing typed or reported the second helper did not wait")
	}
	if !secondEnters(0, 4) {
		t.Fatal("after Evaluate measured four, the second helper still waited")
	}
	if secondEnters(1, 4) {
		t.Fatal("a typed 1 was overridden by the measurement")
	}
}
