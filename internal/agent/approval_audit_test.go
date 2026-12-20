package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestUnavailableIdentityStillAsksForRead3al(t *testing.T) {
	for _, role := range []string{"c", "e"} {
		t.Run(role, func(t *testing.T) {
			cfg := config.Defaults(t.TempDir())
			cfg.Shell.ServiceAccount.Enabled = true
			cfg.Approval.Mode = config.ApprovalModeAll
			read := &unprovisionedTool{name: "read_file"}
			bus := events.NewBus()
			seen, unsubscribe := bus.Subscribe()
			defer unsubscribe()
			r := &Runner{bus: bus, tools: tools.New(read), cfg: func() config.Config { return cfg }}
			r.gate = NewGate(bus, r.cfg)
			s := &session.Session{ID: "audit", Role: role, Workspace: t.TempDir(), ToolsEnabled: map[string]bool{"read_file": true}}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			done := make(chan tools.CallOutcome, 1)
			go func() { done <- r.executeTool(ctx, s, "run", "read", "read_file", map[string]any{"path": "file"}) }()
			nextApprovalEvent(t, seen)
			if err := r.gate.Decide(s.ID, "read", "deny"); err != nil {
				t.Fatal(err)
			}
			if got := <-done; got.OK || read.normal != 0 || read.override != 0 {
				t.Fatalf("denied call executed: %+v", got)
			}
		})
	}
}

func TestSkillMutationIgnoresSavedFileApproval3al(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	bus := events.NewBus()
	seen, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	g := NewGate(bus, func() config.Config { return cfg })
	g.SetStandingGrantStore(filepath.Join(t.TempDir(), "grants.json"))
	s := &session.Session{ID: "audit", Workspace: t.TempDir()}
	args := map[string]any{"path": "SKILL.md"}
	if err := g.saveStandingGrant(standingGrant(s, "write_file", args, "policy")); err != nil {
		t.Fatal(err)
	}
	args["skill_path"] = "SKILL.md"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, id := range []string{"first", "second"} {
		done := make(chan string, 1)
		go func() { decision, _ := g.WaitPolicyDecision(ctx, s, "run", id, "write_file", args); done <- decision }()
		nextApprovalEvent(t, seen)
		if err := g.Decide(s.ID, id, "once"); err != nil {
			t.Fatal(err)
		}
		if decision := <-done; decision != "once" {
			t.Fatalf("decision=%q", decision)
		}
	}
}

func TestHelperReturnRequiresParentApproval3al(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Approval.Mode = config.ApprovalModeMutating
	bus := events.NewBus()
	seen, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	r := NewRunner(bus, tools.New(), nil, nil, func() config.Config { return cfg })
	parent := &session.Session{ID: "parent", Workspace: t.TempDir(), Run: session.RunState{RunID: "run"}}
	copy, err := newHelperCopy(parent.Workspace, delegateCopyFiles, delegateCopyBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	if err := os.WriteFile(filepath.Join(copy.Root, "new.txt"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, _, _, err := r.finishHelperCopy(ctx, parent, "child", "helper-one", copy); done <- err }()
	card := nextApprovalEvent(t, seen).Data.(map[string]any)
	if err := r.gate.Decide(parent.ID, card["call_id"].(string), "deny"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("denied helper return succeeded")
	}
	if _, err := os.Stat(filepath.Join(parent.Workspace, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("denied return changed source: %v", err)
	}
}

func TestPermissionCardsOfferAndStoreExactAlways3az(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Credentials.AskBeforeUse = true
	bus := events.NewBus()
	seen, unsub := bus.Subscribe()
	defer unsub()
	g := NewGate(bus, func() config.Config { return cfg })
	g.SetStandingGrantStore(filepath.Join(t.TempDir(), "grants.json"))
	s := &session.Session{ID: "audit", Workspace: t.TempDir()}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cases := []struct {
		name, kind string
		args       map[string]any
	}{
		{"shell", "command", map[string]any{"command": "echo hello"}},
		{"run_script", "command", map[string]any{"source": "print(1)", "language": "python"}},
		{"read_file", "folder", map[string]any{"path": "read.txt"}},
		{"call_service", "host", map[string]any{"approval_host": "https://example.test"}},
		{"worktree.change", "repo", map[string]any{"repo": "repo"}},
	}
	for _, c := range cases {
		done := make(chan string, 1)
		go func() { decision, _ := g.WaitPolicyDecision(ctx, s, "run", c.name, c.name, c.args); done <- decision }()
		card := nextApprovalEvent(t, seen).Data.(map[string]any)
		grant := card["standing_grant"].(StandingGrant)
		if grant.Kind != c.kind {
			t.Fatalf("%s grant=%+v", c.name, grant)
		}
		choices := card["approval_choices"].([][]string)
		if len(choices) != 4 || choices[0][0] != "once" || choices[1][0] != "session" || choices[2][0] != "always" || choices[3][0] != "deny" {
			t.Fatalf("choices=%v", choices)
		}
		if err := g.Decide(s.ID, c.name, "always"); err != nil {
			t.Fatal(err)
		}
		if <-done != "approve" {
			t.Fatal("approval not applied")
		}
		if !g.hasStandingGrant(grant.ID) {
			t.Fatal("missing saved grant")
		}
		if decision, err := g.WaitPolicyDecision(ctx, s, "run", "reuse", c.name, c.args); decision != "approve" || err != nil {
			t.Fatalf("reuse=%s %v", decision, err)
		}
	}
	entry := credential.Entry{Name: "fixture-key", Kind: "key", Origin: "https://example.test", StoredAt: "revision1"}
	done := make(chan error, 1)
	go func() { done <- g.WaitCredential(ctx, s, "run", "key", entry, entry.Origin, "read") }()
	card := nextApprovalEvent(t, seen).Data.(map[string]any)
	if card["standing_grant"].(StandingGrant).Kind != "key" {
		t.Fatal(card)
	}
	if err := g.Decide(s.ID, "key", "always"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := g.WaitCredential(ctx, s, "run", "reuse-key", entry, entry.Origin, "read"); err != nil {
		t.Fatal(err)
	}
	if len(g.StandingGrants()) != 6 {
		t.Fatalf("grants=%+v", g.StandingGrants())
	}
	// A different command or destination must receive its own decision.
	changed := make(chan string, 1)
	go func() {
		d, _ := g.WaitPolicyDecision(ctx, s, "run", "changed", "shell", map[string]any{"command": "echo different"})
		changed <- d
	}()
	nextApprovalEvent(t, seen)
	if err := g.Decide(s.ID, "changed", "deny"); err != nil {
		t.Fatal(err)
	}
	if <-changed != "deny" {
		t.Fatal("another command reused the grant")
	}
	go func() { done <- g.WaitCredential(ctx, s, "run", "other-key", entry, "https://other.test", "read") }()
	nextApprovalEvent(t, seen)
	if err := g.Decide(s.ID, "other-key", "deny"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("another destination reused the grant")
	}

	s.MarkExternalContentSeen()
	denied := make(chan string, 1)
	go func() { d, _ := g.WaitPolicyDecision(ctx, s, "run", "outside", "shell", cases[0].args); denied <- d }()
	card = nextApprovalEvent(t, seen).Data.(map[string]any)
	if card["standing_grant"] != nil || len(card["approval_choices"].([][]string)) != 3 {
		t.Fatal(card)
	}
	if err := g.Decide(s.ID, "outside", "always"); err == nil {
		t.Fatal("outside card accepted Always")
	}
	if err := g.Decide(s.ID, "outside", "deny"); err != nil {
		t.Fatal(err)
	}
	if <-denied != "deny" {
		t.Fatal("denial not applied")
	}
}
