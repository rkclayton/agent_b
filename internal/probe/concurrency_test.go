package probe

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// standIn serves `slots` requests at once, each taking `each`; the rest wait for a free slot.
// dropAt > 0 drops every request that arrives while dropAt-1 are already in flight.
func standIn(slots, dropAt int, each time.Duration) ConcurrencySend {
	gate := make(chan struct{}, slots)
	var inFlight atomic.Int32
	return func(ctx context.Context) (int, error) {
		if count := inFlight.Add(1); dropAt > 0 && int(count) >= dropAt {
			inFlight.Add(-1)
			return 0, errors.New("EOF")
		}
		defer inFlight.Add(-1)
		gate <- struct{}{}
		defer func() { <-gate }()
		select {
		case <-time.After(each):
			return 20, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

// Item 356 check 4.
func TestRunsAtOnceIsMeasured356(t *testing.T) {
	for _, c := range []struct {
		name          string
		slots, dropAt int
		want          int
	}{
		{"serves four and reports nothing", 4, 0, 4},
		{"serves one", 1, 0, 1},
		{"drops the second with no sentence", 8, 2, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, steps := MeasureConcurrency(context.Background(), standIn(c.slots, c.dropAt, 150*time.Millisecond))
			if got != c.want {
				t.Fatalf("measured %d, want %d: %+v", got, c.want, steps)
			}
			if last := steps[len(steps)-1]; c.want < 8 && last.Failure == "" {
				t.Fatalf("the last level tried passed: %+v", steps)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, steps := MeasureConcurrency(ctx, standIn(4, 0, time.Millisecond)); got != 1 || steps[0].Failure != "stopped" {
		t.Fatalf("stopped: %d %+v", got, steps)
	}
}
