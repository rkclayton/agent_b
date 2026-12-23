package cron

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestACheckKeepsARunFromStartingOnlyWhereItIsSet3dd(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	ran, asked, given := 0, 0, ""
	reply := CheckReply{}
	m := New(t.TempDir(), func() time.Time { return now }, func(ctx context.Context, _ Job) Result {
		ran++
		given = CheckReplyFrom(ctx)
		return Result{Answer: "ok"}
	})
	m.SetChecker(func(context.Context, Job) CheckReply { asked++; return reply })
	made, err := m.Apply(t.Context(), Args{Action: "create", Schedule: "in 5m", Prompt: "once"})
	if err != nil {
		t.Fatal(err)
	}
	set := func(check Check) error {
		_, err := m.Apply(t.Context(), Args{Action: "update", JobID: made.Job.ID, Check: &check})
		return err
	}
	if set(Check{Service: "watcher"}) == nil {
		t.Fatal("a check with nothing to read was saved")
	}
	if err := set(Check{Service: "watcher", Operation: "pending"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Minute)
	if err := m.Tick(t.Context()); err != nil || ran != 0 || asked != 1 {
		t.Fatalf("ran=%d asked=%d err=%v", ran, asked, err)
	}
	// a one-time job is kept for the person rather than dropped without having run
	if jobs := m.Jobs(); len(jobs) != 1 || !jobs[0].Paused || jobs[0].Recent[0].Outcome != "nothing" {
		t.Fatalf("jobs=%+v", jobs)
	}
	// the person's own Run now always runs
	if _, err := m.Apply(t.Context(), Args{Action: "run", JobID: made.Job.ID}); err != nil || ran != 1 || given != "" {
		t.Fatalf("ran=%d given=%q err=%v", ran, given, err)
	}
	made, _ = m.Apply(t.Context(), Args{Action: "create", Schedule: "every 5m", Prompt: "again"})
	_ = set(Check{Service: "watcher", Operation: "pending"})
	reply = CheckReply{Body: "two alerts"}
	now = now.Add(6 * time.Minute)
	if err := m.Tick(t.Context()); err != nil || ran != 2 || given != "two alerts" {
		t.Fatalf("ran=%d given=%q err=%v", ran, given, err)
	}
	// closing the app during a check leaves the job due and unmarked
	ctx, cancel := context.WithCancel(t.Context())
	m.SetChecker(func(context.Context, Job) CheckReply { cancel(); return CheckReply{Failure: "canceled"} })
	now = now.Add(6 * time.Minute)
	_ = m.Tick(ctx)
	if job := m.Jobs()[0]; job.Next.After(now) || len(job.Recent) != 1 || ran != 2 {
		t.Fatalf("job=%+v", job)
	}
	if err := set(Check{}); err != nil {
		t.Fatal(err)
	}
	if job := m.Jobs()[0]; job.Check != nil || job.Recent != nil {
		t.Fatalf("job=%+v", job)
	}
}

// The store at its bound: a thousand jobs, each with a check and a full recent list.
func TestACheckedDueTimeAtTheStoresBound3dd(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	m := New(t.TempDir(), func() time.Time { return now }, nil)
	m.SetChecker(func(context.Context, Job) CheckReply { return CheckReply{} })
	for i := range maxJobs {
		job := Job{ID: fmt.Sprintf("%016x", i), Name: "job", Schedule: "every 1d", Repeating: true, Prompt: "p", Next: now.Add(time.Hour), Check: &Check{"watcher", "pending"}}
		for range recentLimit {
			job.Recent = append(job.Recent, Due{At: now, Outcome: "check_failed", Reason: "connection refused"})
		}
		m.jobs = append(m.jobs, job)
	}
	m.jobs[0].Next = now
	if err := m.saveLocked(); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if err := m.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Logf("one checked due time beside %d full jobs (%d KB) took %s", maxJobs, m.storeInfo.Size()>>10, time.Since(started))
	if m.jobs[0].Recent[0].Outcome != "nothing" || len(m.jobs[0].Recent) != recentLimit {
		t.Fatalf("job=%+v", m.jobs[0])
	}
}
