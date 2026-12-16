package cron

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestOwnedJobsSurviveRestartAndFailedDeletion(t *testing.T) {
	root := t.TempDir()
	manager := New(root, nil, nil)
	manager.RequireOwners(nil)
	owner := ChatRef{ID: "fixture-chat", CreatedAt: "2026-12-13T00:00:00Z"}
	other := ChatRef{ID: owner.ID, CreatedAt: "2026-12-13T01:00:00Z"}
	for _, ref := range []ChatRef{owner, owner, other} {
		if _, err := manager.Apply(t.Context(), Args{Action: "create", Owner: &ref, Schedule: "every 6h", Prompt: "fixture"}); err != nil {
			t.Fatal(err)
		}
	}
	failed := errors.New("journal unavailable")
	if err := manager.DeleteOwner(owner, func() error { return failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	manager = New(root, nil, nil)
	manager.RequireOwners(nil)
	if jobs := manager.Jobs(); len(jobs) != 3 || jobs[0].Owner.Profile == "" {
		t.Fatalf("jobs failed to survive restart: %+v", jobs)
	}
	if err := manager.DeleteOwner(owner, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if jobs := New(root, nil, nil).Jobs(); len(jobs) != 1 || jobs[0].Owner.CreatedAt != other.CreatedAt {
		t.Fatalf("wrong ownership after deletion: %+v", jobs)
	}
}

func TestLegacyScheduleWaitsForExplicitAttachment(t *testing.T) {
	start := time.Now()
	root := t.TempDir()
	old := New(root, func() time.Time { return start }, nil)
	created, err := old.Apply(t.Context(), Args{Action: "create", Schedule: "in 1m", Prompt: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	next := New(root, func() time.Time { return start.Add(time.Hour) }, func(context.Context, Job) Result { calls++; return Result{} })
	next.RequireOwners(nil)
	if err := next.Tick(t.Context()); err != nil || calls != 0 || len(next.Jobs()) != 1 {
		t.Fatalf("legacy job ran or disappeared: calls=%d, %v", calls, err)
	}
	if _, err := next.StartNow(created.Job.ID); err == nil {
		t.Fatal("manual start accepted an unowned job")
	}
}
func TestOverdueUnownedJobWarnsOnceWithoutRunning38p(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	m := New(root, func() time.Time { return now }, nil)
	if _, err := m.Apply(t.Context(), Args{Action: "create", Schedule: "in 1m", Prompt: "fixture"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	sent := 0
	for range 2 {
		m = New(root, func() time.Time { return now }, nil)
		m.RequireOwners(nil)
		m.SetHooks(nil, func(_ Job, r Result, _ bool) {
			if r.Notify && r.Failed {
				sent++
			}
		})
		if err := m.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		if j := m.Jobs()[0]; j.LastFailure != missingOwner || j.Runs != 0 || sent != 1 {
			t.Fatal(j, sent)
		}
	}
}

func TestFailedTimedOutAndAbandonedScheduleNotices38p(t *testing.T) {
	for _, reason := range []string{"failed", "Scheduled run reached its time limit.", interruptedRun} {
		root := t.TempDir()
		now := time.Now()
		clock := func() time.Time { return now }
		owner := ChatRef{ID: "fixture", CreatedAt: now.Format(time.RFC3339Nano)}
		calls, sent := 0, 0
		run := func(context.Context, Job) Result {
			calls++
			return Result{Failed: true, Failure: reason, Interrupted: reason == interruptedRun}
		}
		m := New(root, clock, run)
		m.RequireOwners(nil)
		if _, err := m.Apply(t.Context(), Args{Action: "create", Schedule: "every 1h", Prompt: "fixture", Owner: &owner}); err != nil {
			t.Fatal(err)
		}
		now = now.Add(5 * time.Hour)
		for range 2 {
			m = New(root, clock, run)
			m.RequireOwners(nil)
			m.SetHooks(nil, func(_ Job, r Result, _ bool) {
				if r.Notify && r.Failed && r.Failure == reason {
					sent++
				}
			})
			if err := m.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			want := reason
			if calls == 2 && reason == interruptedRun {
				want = ""
			}
			if m.Jobs()[0].LastFailure != want || sent != 1 {
				t.Fatal(reason, sent, m.Jobs())
			}
			run = func(context.Context, Job) Result { calls++; return Result{Answer: "[SILENT]"} }
		}
		if calls != map[bool]int{true: 2, false: 1}[reason == interruptedRun] || m.Jobs()[0].Runs != 1 {
			t.Fatal(reason, calls, m.Jobs())
		}
	}
}
