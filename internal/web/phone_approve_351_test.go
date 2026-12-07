package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/tools"
)

// Item 351 check 9: on a card that offers a saved scope, a paired phone's "approve" — its
// plain yes — grants what the desktop's "Just once" grants: this call, and no standing grant.
func TestAPhonesYesOnAScopedCardGrantsOnce351(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	item, err := registry.Create("Scoped", server.ConfigSnapshot().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	asking := func() config.Config {
		cfg := server.ConfigSnapshot()
		cfg.Approval.Mode = config.ApprovalModeMutating
		return cfg
	}
	runner := agent.NewRunner(server.bus, tools.New(), nil, server.Connection, asking)
	server.SetRuntime(nil, runner, nil)
	runner.Gate().SetStandingGrantStore(filepath.Join(t.TempDir(), "standing-grants.json"))
	cards, unsubscribe := server.bus.Subscribe()
	defer unsubscribe()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan string, 1)
	go func() {
		decision, err := runner.Gate().WaitPolicyDecision(ctx, item, "r1", "scoped", "write_file", map[string]any{"path": "notes.txt"})
		if err != nil {
			decision = err.Error()
		}
		result <- decision
	}()
	for {
		select {
		case event := <-cards:
			if event.Type != events.ApprovalRequired {
				continue
			}
			if grant, _ := event.Data.(map[string]any)["standing_grant"]; grant == nil {
				t.Fatalf("the card offers no saved scope: %+v", event.Data)
			}
			body, _ := json.Marshal(map[string]string{"session_id": item.ID, "call_id": "scoped", "decision": "approve"})
			answer := dispatch(t, server, fmt.Sprintf(`{"v":1,"kind":"request","id":"yes","route":"approve","body":%s}`, body))
			if answer.Status != http.StatusOK {
				t.Fatalf("approve = %d %s", answer.Status, answer.Body)
			}
			if got := <-result; got != "once" {
				t.Fatalf("the run was told %q", got)
			}
			if grants := runner.Gate().StandingGrants(); len(grants) != 0 {
				t.Fatalf("a phone's yes saved %+v", grants)
			}
			return
		case got := <-result:
			t.Fatalf("no card was raised: %q", got)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
