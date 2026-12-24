package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"harness/internal/events"
)

// A reply that ends in the old sentence raises no card, and neither does a finished run
// while a draft skill lies in the exchange folder.
func TestAFinishedRunOffersNoSkill3dh(t *testing.T) {
	draft := ""
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			fmt.Fprint(w, `{"data":[{"id":"fixture"}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", "Done.\n\nAdd "+filepath.ToSlash(draft)+" as a skill")
	}))
	defer model.Close()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	runs, _ := scheduledFixture(t, model.URL)
	settings := runs.cfg()
	exchange, err := settings.ResolvedExchangeFolder()
	if rel, inside := filepath.Rel(home, exchange); err != nil || inside != nil || !filepath.IsLocal(rel) {
		t.Fatalf("the exchange folder is not this test's own: %v", err)
	}
	draft = filepath.Join(exchange, "skills", "fixture-draft")
	if err := os.MkdirAll(draft, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(draft, "SKILL.md"), []byte("---\nname: fixture-draft\ndescription: Draft fixture.\n---\nSteps.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	owner, err := runs.registry.Create("owner", settings.DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	stream, dropped, unsubscribe := runs.bus.ListenMatchingUntilDrop("fixture", func(event events.Event) bool {
		return event.SessionID == owner.ID && (event.Type == events.ApprovalRequired || event.Type == events.RunStopped)
	})
	defer unsubscribe()
	if _, err := runs.scheduler.Submit(t.Context(), owner.ID, "tidy the notes"); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-stream:
		if event.Type != events.RunStopped {
			t.Fatalf("a finished run raised a card: %+v", event.Data)
		}
	case <-dropped:
		t.Fatal("events dropped")
	case <-time.After(10 * time.Second):
		t.Fatal("the run did not finish")
	}
}
