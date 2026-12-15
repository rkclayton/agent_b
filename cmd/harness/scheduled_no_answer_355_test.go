package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/cron"
	"harness/internal/events"
)

// Item 355: a model server that takes the connection and closes it with no answer. The run loop's
// own four tries (2 s, 5 s and 10 s apart) end the run before any answer; the scheduled run is then
// not the job's run for its period: it is retryable and names the model server not answering.
func TestAScheduledRunTheModelNeverAnsweredIsTriedLater355(t *testing.T) {
	if testing.Short() {
		t.Skip("the run loop's own tries take 17 seconds")
	}
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		connection, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			connection.Close()
		}
	}))
	defer model.Close()
	runs, _ := scheduledFixture(t, model.URL)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	started := time.Now()
	got := runs.run(ctx, cron.Job{Name: "weekly fixture", Prompt: "Summarize the fixture."})
	elapsed := time.Since(started)
	t.Logf("tries=%d elapsed=%s failed=%v retryable=%v failure=%q", requests.Load(), elapsed.Round(time.Second), got.Failed, got.Retryable, got.Failure)
	if requests.Load() != 4 || elapsed < 16*time.Second {
		t.Fatalf("the run loop made %d tries in %s", requests.Load(), elapsed)
	}
	if !got.Failed || !got.Retryable || !strings.HasPrefix(got.Failure, scheduledNoAnswer) {
		t.Fatalf("a run the model never answered: %+v", got)
	}
}

// dropAfter answers the first `answers` model requests with a tool call and drops every later one.
func dropAfter(t *testing.T, answers int32) (*httptest.Server, *atomic.Int32) {
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			w.Write([]byte(`{"data":[{"id":"fixture"}]}`))
			return
		}
		if requests.Add(1) <= answers {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"list-fixture","type":"function","function":{"name":"list_dir","arguments":"{\"path\":\".\"}"}}]},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n"))
			return
		}
		if connection, _, err := w.(http.Hijacker).Hijack(); err == nil {
			connection.Close()
		}
	}))
	t.Cleanup(model.Close)
	return model, &requests
}

// Checks 2-5 of item 355 on the owner-chat path and the plain path.
func TestScheduledNoAnswerAcrossPaths355(t *testing.T) {
	if testing.Short() {
		t.Skip("each case waits on the run loop's own tries")
	}
	owned := func(t *testing.T, answers int32) cron.Job {
		model, _ := dropAfter(t, answers)
		runs, root := scheduledFixture(t, model.URL)
		owner, err := runs.registry.Create("owner", runs.cfg().DefaultAgentID(), "")
		if err != nil {
			t.Fatal(err)
		}
		manager := cron.New(root, nil, runs.run)
		runs.manager = manager
		runs.web.SetSchedules(manager)
		manager.SetReportPublisher(runs.web.PublishOwnedScheduleReport)
		ref := cron.ChatRef{ID: owner.ID, CreatedAt: owner.CreatedAt.UTC().Format(time.RFC3339Nano)}
		created, err := manager.Apply(t.Context(), cron.Args{Action: "create", Schedule: "every 2h", Name: "owned fixture", Prompt: "Summarize the fixture.", Owner: &ref})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		if _, err := manager.Apply(ctx, cron.Args{Action: "run", JobID: created.Job.ID}); err != nil {
			t.Fatal(err)
		}
		jobs := manager.Jobs()
		if len(jobs) != 1 {
			t.Fatalf("jobs: %+v", jobs)
		}
		return jobs[0]
	}
	t.Run("owner chat, never answered", func(t *testing.T) {
		t.Parallel()
		job := owned(t, 0)
		if job.LastOutcome != "retry_pending" || job.RetryCount != 1 || job.Runs != 0 {
			t.Fatalf("outcome=%s retries=%d runs=%d", job.LastOutcome, job.RetryCount, job.Runs)
		}
	})
	t.Run("owner chat, reached the model then dropped", func(t *testing.T) {
		t.Parallel()
		job := owned(t, 1)
		if job.LastOutcome != "failed" || job.RetryCount != 0 || job.Runs != 1 || strings.HasPrefix(job.LastFailure, scheduledNoAnswer) {
			t.Fatalf("a run that reached the model is counted as before: outcome=%s retries=%d runs=%d failure=%q", job.LastOutcome, job.RetryCount, job.Runs, job.LastFailure)
		}
	})
	t.Run("plain, reached the model then dropped", func(t *testing.T) {
		t.Parallel()
		model, _ := dropAfter(t, 1)
		runs, _ := scheduledFixture(t, model.URL)
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		got := runs.run(ctx, cron.Job{Name: "plain fixture", Prompt: "Summarize the fixture."})
		if !got.Failed || got.Retryable || !strings.HasPrefix(got.Failure, "model_") {
			t.Fatalf("a run that reached the model is counted as before: %+v", got)
		}
	})
	t.Run("plain, stopped between tries", func(t *testing.T) {
		t.Parallel()
		model, _ := dropAfter(t, 0)
		runs, _ := scheduledFixture(t, model.URL)
		stream, unsubscribe := runs.bus.Subscribe()
		defer unsubscribe()
		go func() {
			for event := range stream {
				if event.Type == events.ModelRetry {
					runs.scheduler.Stop(event.SessionID, false)
					return
				}
			}
		}()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		started := time.Now()
		got := runs.run(ctx, cron.Job{Name: "stopped fixture", Prompt: "Summarize the fixture."})
		if !got.Failed || got.Retryable || !strings.HasPrefix(got.Failure, "aborted") || time.Since(started) > 10*time.Second {
			t.Fatalf("a stop between tries ends the tries: %+v after %s", got, time.Since(started))
		}
	})
}
