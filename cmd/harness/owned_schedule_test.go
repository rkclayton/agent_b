package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"harness/internal/cron"
)

func TestOwnedScheduleKeepsHistoryAndRunsOnlyTheCurrentPrompt(t *testing.T) {
	requests := make(chan string, 8)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/chat/completions" {
			fmt.Fprint(w, `{"data":[{"id":"fixture"}]}`)
			return
		}
		requests <- string(body)
		w.Header().Set("Content-Type", "text/event-stream")
		answer := "fixture answer"
		if strings.Contains(string(body), "quiet schedule") {
			answer = "[SILENT] fixture quiet answer"
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", answer)
	}))
	defer model.Close()
	runs, root := scheduledFixture(t, model.URL)
	owner, err := runs.registry.Create("owner", runs.cfg().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = runs.scheduler.Submit(t.Context(), owner.ID, "earlier fixture text")
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); owner.IsRunning(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("manual turn did not finish")
		}
	}
	manager := cron.New(root, nil, runs.run)
	runs.manager = manager
	runs.web.SetSchedules(manager)
	manager.SetReportPublisher(runs.web.PublishOwnedScheduleReport)
	initial := len(owner.MessagesCopy())
	for _, task := range []string{"scheduled fixture", "quiet schedule"} {
		ref := cron.ChatRef{ID: owner.ID, CreatedAt: owner.CreatedAt.UTC().Format(time.RFC3339Nano)}
		created, err := manager.Apply(t.Context(), cron.Args{Action: "create", Schedule: "in 1h", Name: task, Prompt: task, Owner: &ref})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		_, err = manager.Apply(ctx, cron.Args{Action: "run", JobID: created.Job.ID})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for len(requests) > 0 {
			body := <-requests
			if strings.Contains(body, task) {
				found = true
				if strings.Contains(body, "earlier fixture text") || (task == "quiet schedule" && strings.Contains(body, "scheduled fixture")) {
					t.Fatalf("the scheduled request reused old chat content: %s", body)
				}
			}
		}
		if !found {
			t.Fatalf("no model request for %s", task)
		}
	}
	if entries := runs.registry.ListEntries(); len(entries) != 1 || entries[0].ID != owner.ID {
		t.Fatalf("scheduled turns created another chat: %+v", entries)
	}
	messages := owner.MessagesCopy()
	if len(messages) != initial+2 || messages[0].Content != "earlier fixture text" || messages[len(messages)-1].Content != "fixture answer" {
		t.Fatalf("unexpected retained messages: %+v", messages)
	}
}
