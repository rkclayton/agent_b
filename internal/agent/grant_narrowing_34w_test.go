package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

// Item 34w: each approval choice grants exactly what its button says.

func askPolicy(t *testing.T, gate *Gate, eventCh <-chan events.Event, s *session.Session, call, name string, args map[string]any, answer string) (string, bool) {
	t.Helper()
	result := make(chan string, 1)
	go func() {
		decision, _ := gate.WaitPolicyDecision(context.Background(), s, "run", call, name, args)
		result <- decision
	}()
	return awaitCard(t, eventCh, result, func() {
		if err := gate.Decide(s.ID, call, answer); err != nil {
			t.Fatal(err)
		}
	})
}

func askBoundary(t *testing.T, gate *Gate, eventCh <-chan events.Event, s *session.Session, call, name string, args map[string]any, answer string) (string, bool) {
	t.Helper()
	result := make(chan string, 1)
	go func() {
		decision, _ := gate.WaitBoundaryDecision(context.Background(), s, "run", call, name, args)
		result <- decision
	}()
	return awaitCard(t, eventCh, result, func() {
		if err := gate.Decide(s.ID, call, answer); err != nil {
			t.Fatal(err)
		}
	})
}

// awaitCard waits for either the answer (no card was raised) or a card, which
// it answers; earlier events in the stream are skipped.
func awaitCard(t *testing.T, eventCh <-chan events.Event, result <-chan string, answer func()) (string, bool) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case decision := <-result:
			return decision, false
		case event := <-eventCh:
			if event.Type != events.ApprovalRequired {
				continue
			}
			answer()
			return <-result, true
		case <-timeout:
			t.Fatal("no card and no answer")
		}
	}
}

// Audit row 3: "Always allow this exact scope" is kept per tool and per kind of
// card, and still lasts until he revokes it.
func TestAlwaysAllowIsKeptPerToolAndCard34w(t *testing.T) {
	bus := events.NewBus()
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeMutating
	gate := NewGate(bus, func() config.Config { return cfg })
	gate.SetStandingGrantStore(filepath.Join(cfg.Workspace, "standing-grants.json"))
	s := &session.Session{ID: "chat", Workspace: cfg.Workspace, Run: session.RunState{Status: "running"}}
	path := map[string]any{"path": "notes.txt"}

	if decision, asked := askPolicy(t, gate, eventCh, s, "c1", "write_file", path, "approve"); !asked || decision != "approve" {
		t.Fatalf("first write: %q asked=%v", decision, asked)
	}
	if decision, asked := askPolicy(t, gate, eventCh, s, "c2", "write_file", path, "deny"); asked || decision != "approve" {
		t.Fatalf("the same tool on the same path asked again: %q asked=%v", decision, asked)
	}
	if _, asked := askPolicy(t, gate, eventCh, s, "c3", "edit_file", path, "deny"); !asked {
		t.Fatal("approving write_file on a path approved edit_file on it")
	}
	if _, asked := askBoundary(t, gate, eventCh, s, "c4", "write_file.operator_override", path, "deny"); !asked {
		t.Fatal("a policy Always answered a Run as you card")
	}
	// lasts until revoked, across a new gate (restart) and a new chat
	again := NewGate(bus, func() config.Config { return cfg })
	again.SetStandingGrantStore(filepath.Join(cfg.Workspace, "standing-grants.json"))
	if decision, asked := askPolicy(t, again, eventCh, &session.Session{ID: "other", Workspace: cfg.Workspace}, "c5", "write_file", path, "deny"); asked || decision != "approve" {
		t.Fatal("the Always did not survive a restart and a new chat")
	}
}

// Check 10: a grant saved by the installed build (no tool, no card) keeps
// exactly the reach it was given: any tool on that kind and subject.
func TestAGrantSavedBeforeItNamedItsToolKeepsItsReach34w(t *testing.T) {
	bus := events.NewBus()
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeMutating
	store := filepath.Join(cfg.Workspace, "standing-grants.json")
	subject := filepath.Join(cfg.Workspace, "notes.txt")
	saved := map[string]map[string]StandingGrant{cfg.Profiles.Active: {
		"folder:" + subject: {ID: "folder:" + subject, Kind: "folder", Subject: subject, PathType: "file"},
	}}
	data, _ := json.Marshal(saved)
	if err := os.WriteFile(store, data, 0o600); err != nil {
		t.Fatal(err)
	}
	gate := NewGate(bus, func() config.Config { return cfg })
	gate.SetStandingGrantStore(store)
	s := &session.Session{ID: "chat", Workspace: cfg.Workspace, Run: session.RunState{Status: "running"}}
	for _, tool := range []string{"write_file", "edit_file"} {
		if decision, asked := askPolicy(t, gate, eventCh, s, "c-"+tool, tool, map[string]any{"path": "notes.txt"}, "deny"); asked || decision != "approve" {
			t.Fatalf("a saved grant stopped covering %s", tool)
		}
	}
	if grants := gate.StandingGrants(); len(grants) != 1 || grants[0].ID != "folder:"+subject {
		t.Fatalf("the saved grant was rewritten: %+v", grants)
	}
	if err := gate.RevokeStandingGrant("folder:" + subject); err != nil {
		t.Fatal(err)
	}
	if _, asked := askPolicy(t, gate, eventCh, s, "c-after", "write_file", map[string]any{"path": "notes.txt"}, "deny"); !asked {
		t.Fatal("a revoked saved grant still answered")
	}
}

// Audit row 5: "Yes, for this chat" on a service call covers that service and
// method as the card showed them.
func TestServiceCallChatGrantCoversItsServiceAndMethod34w(t *testing.T) {
	get := policyChatKey("call_service", map[string]any{"service": "alerts", "method": "get", "path": "/a"})
	if get != policyChatKey("call_service", map[string]any{"service": "alerts", "method": "GET", "path": "/b"}) {
		t.Fatal("a later GET on the same service is not covered")
	}
	for _, other := range []map[string]any{
		{"service": "alerts", "method": "POST"},
		{"service": "billing", "method": "GET"},
		{"service": "alerts", "operation": "list_alerts"},
		{"service": "alerts", "tool": "send"},
	} {
		if policyChatKey("call_service", other) == get {
			t.Fatalf("a GET on alerts covered %v", other)
		}
	}
	runner := &Runner{}
	runner.grantPolicyChat("chat", get)
	if !runner.hasPolicyChatGrant("chat", get) || runner.hasPolicyChatGrant("chat", "call_service") || runner.hasPolicyChatGrant("chat", policyChatKey("call_service", map[string]any{"service": "alerts", "method": "DELETE"})) {
		t.Fatal("the chat grant reached beyond its service and method")
	}
	if policyChatKey("write_file", map[string]any{"path": "x"}) != "write_file" {
		t.Fatal("other tools keep their name")
	}
}

// Audit row 6: a helper connection's "Just once" is once, only a for-this-chat
// answer is remembered, the chat's other grants clear it, and "No" is never kept.
func TestHelperConnectionRemembersOnlyAChatAnswer34w(t *testing.T) {
	bus := events.NewBus()
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	cfg := config.Defaults(t.TempDir())
	cfg.Connections = []config.Connection{{ID: "main", Label: "Main"}, {ID: "helper", Label: "Helper"}}
	runner := &Runner{bus: bus, cfg: func() config.Config { return cfg }, delegateApprovals: map[string]chan struct{}{}, delegateApproved: map[string]bool{}}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "chat", ConnectionID: "main", Run: session.RunState{Status: "running", RunID: "run"}}
	ask := func(answer string) (bool, bool) {
		t.Helper()
		result := make(chan error, 1)
		go func() {
			_, _, err := runner.delegateConnection(context.Background(), s, "Helper")
			result <- err
		}()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case err := <-result:
				return err == nil, false
			case event := <-eventCh:
				if event.Type != events.ApprovalRequired {
					continue
				}
				callID, _ := event.Data.(map[string]any)["call_id"].(string)
				if err := runner.gate.Decide(s.ID, callID, answer); err != nil {
					t.Fatal(err)
				}
				return (<-result) == nil, true
			case <-timeout:
				t.Fatal("no card")
			}
		}
	}
	if ok, asked := ask("once"); !ok || !asked {
		t.Fatal("Just once did not approve the helper")
	}
	if _, asked := ask("deny"); !asked {
		t.Fatal("Just once was remembered")
	}
	if _, asked := ask("session"); !asked {
		t.Fatal("No was remembered")
	}
	if ok, asked := ask("deny"); !ok || asked {
		t.Fatal("Yes, for this chat was not remembered")
	}
	runner.RevokeSessionGrants(s.ID)
	if _, asked := ask("deny"); !asked {
		t.Fatal("Revoke did not clear the helper connection answer")
	}
}

// Audit row 7: the command confirmation's "Don't ask again in this chat" is
// cleared by the same Revoke as the chat's other grants, and replay agrees.
func TestRevokeTurnsTheCommandConfirmationBackOn34w(t *testing.T) {
	bus := events.NewBus()
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	runner := &Runner{bus: bus}
	s := &session.Session{ID: "chat"}
	s.SetUntrustedConfirmOff()
	runner.RevokeChatGrants(s)
	if s.UntrustedConfirmOff() {
		t.Fatal("Revoke left the confirmation off")
	}
	select {
	case event := <-eventCh:
		data := event.Data.(map[string]any)
		if event.Type != events.ShellGrantLapsed || data["rule"] != shellGrantUntrustedConfirmation || data["reason"] != "revoked by the user" {
			t.Fatalf("event=%+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("Revoke recorded nothing")
	}
	runner.RevokeChatGrants(s)
	if len(eventCh) != 0 {
		t.Fatal("a second Revoke recorded a change that did not happen")
	}
}
