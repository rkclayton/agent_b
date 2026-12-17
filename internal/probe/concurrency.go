package probe

import (
	"context"
	"sync"
	"time"
)

// Item 356: how many runs a model server serves at once, measured only when Evaluate is pressed.
// Short requests are sent one, then two, then four, then eight at once. The measurement stops at
// the first level where a request is refused or dropped, or where the total tokens per second is
// not above the level below by a tenth: a server that queues the extra requests answers them all
// but no faster. The result is the highest level that passed, never below one.

// ConcurrencyLevels are the levels tried, in order.
var ConcurrencyLevels = []int{1, 2, 4, 8}

// ConcurrencyStep is what one level did, for the evaluation's log file.
type ConcurrencyStep struct {
	Level           int
	Answered        int
	Tokens          int
	Elapsed         time.Duration
	TokensPerSecond float64
	Failure         string // a fixed word: "", "refused", "faster_not", "stopped"
}

// ConcurrencySend sends one short request and says how many tokens came back.
type ConcurrencySend func(context.Context) (tokens int, err error)

// MeasureConcurrency returns the measured number of runs at once and each level's step.
func MeasureConcurrency(ctx context.Context, send ConcurrencySend) (int, []ConcurrencyStep) {
	return measureConcurrency(ctx, send, ConcurrencyLevels)
}

func MeasureInitialConcurrency(ctx context.Context, send ConcurrencySend) (int, []ConcurrencyStep) {
	return measureConcurrency(ctx, send, []int{1, 2, 3, 4, 5, 6, 7, 8})
}

func measureConcurrency(ctx context.Context, send ConcurrencySend, levels []int) (int, []ConcurrencyStep) {
	measured, previous := 1, 0.0
	var steps []ConcurrencyStep
	for _, level := range levels {
		if ctx.Err() != nil {
			steps = append(steps, ConcurrencyStep{Level: level, Failure: "stopped"})
			break
		}
		step := ConcurrencyStep{Level: level}
		var mu sync.Mutex
		var wait sync.WaitGroup
		failed := false
		started := time.Now()
		for range level {
			wait.Add(1)
			go func() {
				defer wait.Done()
				tokens, err := send(ctx)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					failed = true
					return
				}
				step.Answered++
				step.Tokens += max(1, tokens)
			}()
		}
		wait.Wait()
		step.Elapsed = time.Since(started)
		if seconds := step.Elapsed.Seconds(); seconds > 0 {
			step.TokensPerSecond = float64(step.Tokens) / seconds
		}
		switch {
		case ctx.Err() != nil:
			step.Failure = "stopped"
		case failed:
			step.Failure = "refused"
		case level > 1 && step.TokensPerSecond <= previous*1.1:
			step.Failure = "faster_not"
		}
		steps = append(steps, step)
		if step.Failure != "" {
			break
		}
		measured, previous = level, step.TokensPerSecond
	}
	return measured, steps
}
