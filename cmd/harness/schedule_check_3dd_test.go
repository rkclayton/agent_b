package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/chats"
	"harness/internal/config"
	"harness/internal/cron"
	"harness/internal/tools"
)

// Item 3dd checks 1 and 2: a due job reads its service first, with no model. 204 and an empty
// 200 start nothing, 500 and no answer are failures, a 200 with a body starts the run with
// that body in its context, and a job without a check never asks the service.
func TestAScheduledJobChecksFirst3dd(t *testing.T) {
	var asked, modelCalls atomic.Int32
	var status atomic.Int32
	var body, seen atomic.Value
	body.Store("")
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/agent/pending" {
			t.Errorf("the check sent %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(int(status.Load()))
		_, _ = io.WriteString(w, body.Load().(string))
	}))
	defer service.Close()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		seen.Store(string(raw))
		modelCalls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Looked.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()

	runs, root := scheduledFixture(t, model.URL)
	runs.service = tools.NewCallService(map[string]config.Service{
		"watcher": {BaseURL: service.URL + "/", Kind: "http", Auth: "none", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 64},
		"asks":    {BaseURL: service.URL + "/", Kind: "http", Auth: "none", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 64, RequireConfirmation: true},
		"writes":  {BaseURL: service.URL + "/", Kind: "http", Auth: "none", AllowedMethods: []string{"POST"}, TimeoutS: 5, MaxBodyKB: 64},
	})
	if options := runs.service.CheckOptions(); len(options) != 1 || options[0].Service != "watcher" || !options[0].Path {
		t.Fatalf("offered %+v: only a service that can be read without asking is", options)
	}
	owner, err := runs.registry.Create("owner", runs.cfg().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	manager := cron.New(root, func() time.Time { return now }, runs.run)
	runs.manager = manager
	manager.SetChecker(runs.check)
	manager.SetHooks(nil, runs.finish)
	runs.web.SetSchedules(manager)
	manager.SetReportPublisher(runs.web.PublishOwnedScheduleReport)
	ref := chats.ScheduleOwner(owner)
	made, err := manager.Apply(t.Context(), cron.Args{Action: "create", Schedule: "every 5m", Name: "alerts", Prompt: "look at the alerts", Owner: &ref})
	if err != nil {
		t.Fatal(err)
	}
	due := func() cron.Job {
		t.Helper()
		now = now.Add(6 * time.Minute)
		if err := manager.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		return manager.Jobs()[0]
	}
	if job := due(); asked.Load() != 0 || modelCalls.Load() != 1 || len(job.Recent) != 0 || job.LastOutcome != "done" {
		t.Fatalf("a job without a check asked=%d model=%d job=%+v", asked.Load(), modelCalls.Load(), job)
	}
	if _, err := manager.Apply(t.Context(), cron.Args{Action: "update", JobID: made.Job.ID, Check: &cron.Check{Service: "watcher", Operation: "agent/pending"}}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		status  int
		body    string
		outcome string
		reason  string
		models  int32
	}{
		{204, "", "nothing", "", 1},
		{200, "", "nothing", "", 1},
		{500, "broken", "check_failed", "HTTP 500", 1},
		{404, "", "check_failed", "HTTP 404", 1},
		{200, `{"alerts":["disk full on DB-7"]}`, "ran", "", 2},
		{204, "", "nothing", "", 2},
	} {
		status.Store(int32(step.status))
		body.Store(step.body)
		job := due()
		if got := job.Recent[0]; got.Outcome != step.outcome || got.Reason != step.reason || modelCalls.Load() != step.models || !job.Next.After(now) || job.Paused || job.Occurrence != "" {
			t.Fatalf("%d %q: %+v, model calls %d, job %+v", step.status, step.body, got, modelCalls.Load(), job)
		}
		if step.outcome == "check_failed" != strings.Contains(job.LastFailure, "Check failed: ") {
			t.Fatalf("%d: last failure %q", step.status, job.LastFailure)
		}
		if step.outcome == "ran" {
			var request struct{ Messages []struct{ Content string } }
			_ = json.Unmarshal([]byte(seen.Load().(string)), &request)
			if last := request.Messages[len(request.Messages)-1].Content; !strings.Contains(last, "look at the alerts") || !strings.Contains(last, step.body) {
				t.Fatalf("the run began with %q", last)
			}
		}
	}
	service.Close()
	if job := due(); job.Recent[0].Outcome != "check_failed" || job.Recent[0].Reason == "" || modelCalls.Load() != 2 {
		t.Fatalf("no answer: %+v", job.Recent[0])
	}
	for range 12 {
		due()
	}
	if job := manager.Jobs()[0]; len(job.Recent) != 10 || job.Runs != 2 {
		t.Fatalf("recent=%d runs=%d", len(job.Recent), job.Runs)
	}
}
