package cron

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOwnedStateCommitsOnceAcrossRestart37j(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	owner := ChatRef{ID: "fixture-chat", CreatedAt: now.Format(time.RFC3339Nano)}
	executed, published, notified := 0, 0, 0
	var occurrence string
	run := func(ctx context.Context, job Job) Result {
		executed++
		state := CurrentOccurrence(ctx)
		if !state.Matches(owner.ID, owner.CreatedAt) || state.Matches(owner.ID, "replaced") {
			t.Fatal("attempt did not bind to its actual owner")
		}
		for i := 0; i < 2; i++ {
			if _, err := state.Apply(StateOperation{Action: "append", Key: "used", ItemID: "weather/pattern", Value: json.RawMessage(`"wordplay"`)}); err != nil {
				t.Fatal(err)
			}
		}
		return Result{Answer: "Fixture weather report", ChatID: owner.ID, RunID: "original", Turn: 3}
	}
	first := New(root, clock, run)
	first.RequireOwners(nil)
	first.SetReportPublisher(func(job Job, result Result) error {
		occurrence = result.Occurrence
		return errors.New("fixture interruption after state and report commit")
	})
	created, err := first.Apply(t.Context(), Args{Action: "create", Name: "Weather", Schedule: "daily at 12:00", Prompt: "Fixture", Owner: &owner})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Apply(t.Context(), Args{Action: "pause", JobID: created.Job.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Apply(t.Context(), Args{Action: "run", JobID: created.Job.ID}); err == nil {
		t.Fatal("fixture did not interrupt publication")
	}
	if occurrence == "" || first.Jobs()[0].Occurrence != occurrence {
		t.Fatalf("durable occurrence marker is missing: %+v", first.Jobs())
	}
	verify := func(manager *Manager) {
		t.Helper()
		state, err := manager.InspectState(created.Job.ID, false)
		if err != nil || len(state.History) != 1 || string(state.Values["used"].Value) != `"wordplay"` {
			t.Fatalf("unexpected persisted state: %+v, %v", state, err)
		}
		outputs, err := filepath.Glob(filepath.Join(manager.Root(), "output", created.Job.ID, "*.md"))
		if err != nil || len(outputs) != 1 {
			t.Fatalf("report was duplicated or missing: %v, %v", outputs, err)
		}
		body, err := os.ReadFile(outputs[0])
		if err != nil || strings.TrimSpace(string(body)) != "Fixture weather report" {
			t.Fatalf("unexpected durable report: %q, %v", body, err)
		}
	}
	verify(first)
	next := New(root, clock, run)
	next.RequireOwners(nil)
	next.SetReportPublisher(func(job Job, result Result) error {
		if result.Occurrence != occurrence || result.RunID != "original" || result.Turn != 3 {
			t.Fatalf("replay did not preserve the report identity: %+v", result)
		}
		published++
		return nil
	})
	next.SetHooks(func(string) { notified++ }, nil)
	if err := next.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := next.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if executed != 1 || published != 1 || notified != 1 || next.Jobs()[0].Runs != 1 || !next.Jobs()[0].Paused {
		t.Fatalf("unexpected replay effects: %d executions, %d reports, %d notices, %+v", executed, published, notified, next.Jobs())
	}
	verify(next)
	other, err := next.Apply(t.Context(), Args{Action: "create", Name: "Other", Schedule: "daily at 12:00", Prompt: "Fixture", Owner: &owner})
	if err != nil {
		t.Fatal(err)
	}
	otherState, err := next.InspectState(other.Job.ID, false)
	if err != nil || len(otherState.Values) != 0 {
		t.Fatalf("the other job shared state: %+v, %v", otherState, err)
	}
	if err := next.DeleteOwner(owner, func() error { return errors.New("fixture deletion failed") }); err == nil {
		t.Fatal("expected deletion rollback")
	}
	verify(next)
	if err := next.DeleteOwner(owner, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	path, _ := statePath(next.Root(), created.Job.ID)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state remained after deletion: %v", err)
	}
}

func TestOwnedStateCountsFailureSilentAndSeparateOccurrences37j(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	owner := ChatRef{ID: "fixture-chat", CreatedAt: now.Format(time.RFC3339Nano)}
	attempt, notices := 0, 0
	m := New(root, func() time.Time { return now }, func(ctx context.Context, _ Job) Result {
		attempt++
		tx := CurrentOccurrence(ctx)
		for _, operation := range []StateOperation{
			{Action: "append", Key: "sent", ItemID: fmt.Sprint(attempt), Value: json.RawMessage(`"completed"`)},
			{Action: "append", Key: "checkpoint", ItemID: fmt.Sprint(attempt), Value: json.RawMessage(`"quiet"`), Checkpoint: true},
		} {
			if _, err := tx.Apply(operation); err != nil {
				t.Fatal(err)
			}
		}
		switch attempt {
		case 1:
			return Result{Failed: true, Interrupted: true, Failure: "fixture cancelled"}
		case 2:
			return Result{Failed: true, Failure: "fixture failed"}
		case 3:
			if _, err := tx.Apply(StateOperation{Action: "nothing_to_report"}); err != nil {
				t.Fatal(err)
			}
			return Result{Answer: "Everything looks the same."}
		default:
			return Result{Answer: "Same report text"}
		}
	})
	m.RequireOwners(nil)
	var reports []string
	m.SetReportPublisher(func(_ Job, result Result) error { reports = append(reports, result.Occurrence); return nil })
	m.SetHooks(func(string) { notices++ }, nil)
	created, err := m.Apply(t.Context(), Args{Action: "create", Schedule: "daily at 12:00", Prompt: "Fixture", Owner: &owner})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"", "", "quiet", "completed", "completed"} {
		if _, err := m.Apply(t.Context(), Args{Action: "run", JobID: created.Job.ID}); err != nil {
			t.Fatal(err)
		}
		state, err := m.InspectState(created.Job.ID, false)
		if err != nil || len(state.History) != max(0, i-1) {
			t.Fatalf("attempt %d: %+v, %v", i+1, state, err)
		}
		if want != "" && string(state.History[len(state.History)-1].Value) != fmt.Sprintf("%q", want) {
			t.Fatalf("attempt %d applied the wrong staging view: %+v", i+1, state)
		}
	}
	// Interruption and failure each notify, as do both completed reports.
	if len(reports) != 2 || reports[0] == reports[1] || notices != 4 {
		t.Fatalf("separate reports were deduplicated: %v, %d notices", reports, notices)
	}
	if state, err := m.InspectState(created.Job.ID, true); err != nil || len(state.Values) != 0 || len(state.History) != 0 {
		t.Fatalf("reset failed: %+v, %v", state, err)
	}
}

func TestOwnedStateAtItsKeyAndHistoryBounds37j(t *testing.T) {
	tx := &Occurrence{report: cloneState(StateSnapshot{})}
	value := json.RawMessage(fmt.Sprintf("%q", strings.Repeat("x", 880)))
	for i := 0; i < stateKeyLimit; i++ {
		key := fmt.Sprintf("key-%02d", i)
		version := uint64(0)
		if _, err := tx.Apply(StateOperation{Action: "update", Key: key, ExpectVersion: &version, Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	before := time.Now()
	encoded, err := json.Marshal(tx.report.StateSnapshot)
	if err != nil || len(encoded) > stateBytesLimit || len(tx.report.History) != stateHistoryLimit {
		t.Fatalf("state exceeded its bound: %d bytes, %v", len(encoded), err)
	}
	t.Logf("%d keys and %d changes, %d encoded bytes in %s", len(tx.report.Values), len(tx.report.History), len(encoded), time.Since(before))
	stale := uint64(0)
	if _, err := tx.Apply(StateOperation{Action: "update", Key: "key-00", ExpectVersion: &stale, Value: value}); err == nil {
		t.Fatal("a stale update replaced a saved value")
	}
	if _, err := tx.Apply(StateOperation{Action: "append", Key: "one-too-many", ItemID: "extra", Value: value}); err == nil {
		t.Fatal("the key limit was not enforced")
	}
}

func TestOwnedStateClaimSurvivesAnUnwrittenScheduleCursor37j(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	owner := ChatRef{ID: "fixture-chat", CreatedAt: now.Format(time.RFC3339Nano)}
	executions, dispatches := 0, 0
	run := func(ctx context.Context, _ Job) Result {
		executions++
		CurrentOccurrence(ctx).KeepArtifacts([]Artifact{{Path: "fixture.txt", Explicit: true}})
		return Result{Answer: "One report"}
	}
	manager := New(root, clock, run)
	manager.RequireOwners(nil)
	jobs := filepath.Join(manager.Root(), "jobs.json")
	backup := filepath.Join(manager.Root(), "fixture-backup.json")
	manager.SetHooks(nil, func(_ Job, result Result, _ bool) {
		dispatches++
		if !result.Notify || len(result.Artifacts) != 1 {
			t.Fatalf("invalid claimed delivery: %+v", result)
		}
		// An unavailable cursor simulates interruption after dispatch was
		// claimed, before the scheduler recorded the occurrence as complete.
		if err := os.Rename(jobs, backup); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(jobs, 0700); err != nil {
			t.Fatal(err)
		}
	})
	created, err := manager.Apply(t.Context(), Args{Action: "create", Schedule: "daily at 12:00", Prompt: "Fixture", Owner: &owner})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply(t.Context(), Args{Action: "run", JobID: created.Job.ID}); err == nil {
		t.Fatal("unavailable cursor was not detected")
	}
	if err := os.Remove(jobs); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, jobs); err != nil {
		t.Fatal(err)
	}
	restarted := New(root, clock, run)
	restarted.RequireOwners(nil)
	restarted.SetHooks(nil, func(_ Job, _ Result, _ bool) { dispatches++ })
	if err := restarted.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if executions != 1 || dispatches != 1 || restarted.Jobs()[0].Runs != 1 || restarted.Jobs()[0].Occurrence != "" {
		t.Fatalf("the claim did not survive restart: %d executions, %d deliveries", executions, dispatches)
	}
}
