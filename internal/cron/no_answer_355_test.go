package cron

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Item 355 checks 2 and 3: a run the model server never answered is retryable and carries the
// plain words; the scheduler tries again at 5, 15 and 30 minutes, inside the period.
func TestAJobWhoseModelServerDidNotAnswerIsTriedLater355(t *testing.T) {
	const words = "The model server did not answer - The connection to the model server dropped."
	for _, comesBack := range []bool{true, false} {
		name := "never answers"
		if comesBack {
			name = "answers after three minutes"
		}
		t.Run(name, func(t *testing.T) {
			now, calls, notices := base, 0, 0
			var down time.Time
			manager := New(t.TempDir(), func() time.Time { return now }, func(context.Context, Job) Result {
				calls++
				if down.IsZero() {
					down = now
				}
				if comesBack && now.Sub(down) >= 3*time.Minute {
					return Result{Answer: "fixture answer"}
				}
				return Result{Failed: true, Retryable: true, Failure: words}
			})
			manager.SetHooks(func(string) { notices++ }, nil)
			created, err := manager.Apply(context.Background(), Args{Action: "create", Schedule: "every 2h", Prompt: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			period := created.Job.Next
			now = period
			for _, delay := range []time.Duration{0, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, 30 * time.Minute} {
				now = now.Add(delay)
				if err := manager.Tick(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			jobs := manager.Jobs()
			if len(jobs) != 1 || jobs[0].Runs != 1 || notices > 1 || !jobs[0].Next.Equal(period.Add(2*time.Hour)) {
				t.Fatalf("calls=%d notices=%d jobs=%+v", calls, notices, jobs)
			}
			if comesBack {
				if calls != 2 || jobs[0].LastOutcome != "done" || jobs[0].LastFailure != "" {
					t.Fatalf("calls=%d job=%+v", calls, jobs[0])
				}
				return
			}
			if calls != 4 || notices != 1 || jobs[0].LastOutcome != "failed" || !strings.HasPrefix(jobs[0].LastFailure, "The model server did not answer") {
				t.Fatalf("calls=%d notices=%d job=%+v", calls, notices, jobs[0])
			}
		})
	}
}
