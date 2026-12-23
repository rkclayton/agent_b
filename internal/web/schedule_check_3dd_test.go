package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"harness/internal/chats"
	"harness/internal/config"
	"harness/internal/cron"
	"harness/internal/tools"
)

// Item 3dd: the page saves a check only for a read a saved service offers without asking.
func TestThePageSavesAJobsCheck3dd(t *testing.T) {
	fixture := newAgentConnectionFixture(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	server := fixture.server
	manager := cron.New(t.TempDir(), nil, nil)
	server.SetSchedules(manager)
	server.SetScheduleChecks(tools.NewCallService(map[string]config.Service{
		"watcher": {BaseURL: "https://watcher.example/", Kind: "http", Auth: "none", AllowedMethods: []string{"GET"}},
		"writes":  {BaseURL: "https://writes.example/", Kind: "http", Auth: "none", AllowedMethods: []string{"POST"}},
	}))
	owner := chats.ScheduleOwner(fixture.session)
	made, err := manager.Apply(t.Context(), cron.Args{Action: "create", Schedule: "every 5m", Prompt: "fixture", Owner: &owner})
	if err != nil {
		t.Fatal(err)
	}
	next := made.Job.Next
	for _, step := range []struct {
		check string
		code  int
		saved string
	}{
		{`{"service":"writes","operation":"x"}`, http.StatusConflict, ""},
		{`{"service":"unknown","operation":"x"}`, http.StatusConflict, ""},
		{`{"service":"watcher","operation":""}`, http.StatusConflict, ""},
		{`{"service":"watcher","operation":"agent/pending"}`, http.StatusOK, "agent/pending"},
		{`{"service":""}`, http.StatusOK, ""},
	} {
		request := httptest.NewRequest(http.MethodPost, "/api/schedules", strings.NewReader(`{"action":"update","id":"`+made.Job.ID+`","check":`+step.check+`}`))
		answer := httptest.NewRecorder()
		server.scheduleRequest(answer, request)
		saved := ""
		if job := manager.Jobs()[0]; job.Check != nil {
			saved = job.Check.Operation
		} else if !job.Next.Equal(next) {
			t.Fatal("setting a check moved the next run")
		}
		if answer.Code != step.code || saved != step.saved {
			t.Fatalf("%s: %d %s saved=%q", step.check, answer.Code, answer.Body, saved)
		}
		if step.code == http.StatusOK && (!strings.Contains(answer.Body.String(), `"checks":[{"service":"watcher","path":true}]`)) {
			t.Fatalf("%s", answer.Body)
		}
	}
}
