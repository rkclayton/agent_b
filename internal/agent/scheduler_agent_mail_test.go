package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"harness/internal/events"
)

func TestPersonStartsBeforeQueuedAgentMail794(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	openSlot := func() { once.Do(func() { close(release) }) }
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	defer openSlot()

	_, connection, busy, scheduler := schedulerFixture(t, model.URL)
	defer scheduler.EndForAppClose()
	mail, err := scheduler.registry.Create("Agent mail", connection.ID, busy.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	person, err := scheduler.registry.Create("Person", connection.ID, busy.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	stream, unsubscribe := scheduler.bus.Subscribe()
	defer unsubscribe()
	ctx := context.Background()
	if first, err := scheduler.Submit(ctx, busy.ID, "hold the model"); err != nil || first.Queued {
		t.Fatalf("initial submission %+v, %v", first, err)
	}
	if queued, err := scheduler.Submit(WithAgentMail(ctx, events.AgentMail{From: "Agent"}), mail.ID, "agent job"); err != nil || !queued.Queued {
		t.Fatalf("agent submission %+v, %v", queued, err)
	}
	if queued, err := scheduler.Submit(ctx, person.ID, "my message"); err != nil || !queued.Queued {
		t.Fatalf("personal submission %+v, %v", queued, err)
	}
	openSlot()
	deadline := time.After(5 * time.Second)
	for _, want := range []string{person.ID, mail.ID} {
		for {
			select {
			case event := <-stream:
				if event.Type != events.RunStarted || event.SessionID == busy.ID {
					continue
				}
				if event.SessionID != want {
					t.Fatalf("started %s, want %s", event.SessionID, want)
				}
			case <-deadline:
				t.Fatal("waiting for queued runs")
			}
			break
		}
	}
}
