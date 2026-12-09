package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/session"
	"harness/internal/tools"
)

func rememberRig35h(t *testing.T, budget int) (*tools.Registry, *memory.Manager, *session.Session) {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Memory.MaxTokens = budget
	manager := memory.New(root, func() config.Config { return cfg }, nil)
	chat := &session.Session{ID: "fixture", AgentID: "agent_b", ToolsEnabled: map[string]bool{"remember": true}}
	remember := tools.NewRemember(manager, events.NewBus())
	remember.SetConfig(func() config.Config { return cfg })
	return tools.New(remember), manager, chat
}

func referenceOf35h(t *testing.T, manager *memory.Manager, chat *session.Session, text string) string {
	t.Helper()
	facts, err := manager.Facts(chat.AgentID, "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, fact := range facts {
		if fact.Text == text {
			return fact.Reference
		}
	}
	return ""
}

// Check 1: remember removes a note by reference through the store's own removal,
// names it, keeps it in the removed-notes record, and refuses an unknown reference by name.
func TestRememberRemovesANoteByReference35h(t *testing.T) {
	registry, manager, chat := rememberRig35h(t, config.DefaultMemoryMaxTokens)
	saved := registry.CallDetailed(t.Context(), chat, "remember", map[string]any{"note": "Probe fixture note", "scope": "user", "subject": "Fixture", "fact": "Probe"})
	if !saved.OK {
		t.Fatalf("save: %+v", saved)
	}
	reference := referenceOf35h(t, manager, chat, "Probe fixture note")
	if reference == "" {
		t.Fatal("the saved note has no reference")
	}
	removed := registry.CallDetailed(t.Context(), chat, "remember", map[string]any{"note": "", "scope": "user", "reference": reference})
	if !removed.OK || !strings.Contains(removed.Content, "removed the user note: Probe fixture note") {
		t.Fatalf("removal: %+v", removed)
	}
	if referenceOf35h(t, manager, chat, "Probe fixture note") != "" {
		t.Fatal("the note is still listed after removal")
	}
	path := manager.SharedPath()
	record, err := os.ReadFile(strings.TrimSuffix(path, filepath.Ext(path)) + "-removed" + filepath.Ext(path))
	if err != nil || !strings.Contains(string(record), "Probe fixture note") {
		t.Fatalf("removed-notes record: %v", err)
	}
	again := registry.CallDetailed(t.Context(), chat, "remember", map[string]any{"scope": "user", "reference": reference})
	if again.OK || !strings.Contains(again.Content, reference) || ToolErrorClass(again.Content) != ClassInvalidArgs {
		t.Fatalf("unknown reference: %+v class=%s", again, ToolErrorClass(again.Content))
	}
	empty := registry.CallDetailed(t.Context(), chat, "remember", map[string]any{"note": " ", "scope": "user"})
	if empty.OK || ToolErrorClass(empty.Content) != ClassInvalidArgs {
		t.Fatalf("empty note: %+v class=%s", empty, ToolErrorClass(empty.Content))
	}
}

// Checks 2-4a, (ii), (iii), (vi), (vii): store refusals are classed by cause and say
// what to do; a 4,096-byte fact is saved; a full layer refuses a keyed fact and keeps
// every current fact, as the comment on WriteNoteResult now says.
func TestRememberRefusalsAreClassedByCause35h(t *testing.T) {
	registry, manager, chat := rememberRig35h(t, config.DefaultMemoryMaxTokens)
	whole := strings.Repeat("n", 4096)
	if outcome := registry.CallDetailed(t.Context(), chat, "remember", map[string]any{"note": whole, "scope": "user", "subject": "Fixture", "fact": "Long"}); !outcome.OK {
		t.Fatalf("a 4,096-byte fact was refused: %s", outcome.Content)
	}
	over := registry.CallDetailed(t.Context(), chat, "remember", map[string]any{"note": whole + strings.Repeat("n", 904), "scope": "user", "subject": "Fixture", "fact": "Longer"})
	if over.OK || !strings.Contains(over.Content, "5000 bytes") || !strings.Contains(over.Content, "4096") || ToolErrorClass(over.Content) != ClassInvalidArgs {
		t.Fatalf("oversized fact: %s class=%s", over.Content, ToolErrorClass(over.Content))
	}
	half := registry.CallDetailed(t.Context(), chat, "remember", map[string]any{"note": "Only a key", "scope": "user", "fact": "Address"})
	if half.OK || ToolErrorClass(half.Content) != ClassInvalidArgs {
		t.Fatalf("fact without subject: %s class=%s", half.Content, ToolErrorClass(half.Content))
	}

	registry, manager, chat = rememberRig35h(t, 60)
	var refused tools.CallOutcome
	kept := 0
	for index := 0; index < 20; index++ {
		outcome := registry.CallDetailed(t.Context(), chat, "remember", map[string]any{"note": strings.Repeat("fact text ", 4) + string(rune('a'+index)), "scope": "user", "subject": "Fixture", "fact": string(rune('A' + index))})
		if !outcome.OK {
			refused = outcome
			break
		}
		kept++
	}
	if refused.Content == "" {
		t.Fatal("a full layer accepted every keyed fact")
	}
	for _, want := range []string{"memory is full", "notes", "tokens with this one", "of 60", "Remove a note"} {
		if !strings.Contains(refused.Content, want) {
			t.Fatalf("full refusal %q lacks %q", refused.Content, want)
		}
	}
	if ToolErrorClass(refused.Content) != ClassTooLarge {
		t.Fatalf("full refusal class=%s", ToolErrorClass(refused.Content))
	}
	facts, err := manager.Facts(chat.AgentID, "", false)
	if err != nil || len(facts) != kept {
		t.Fatalf("a refusal changed the current facts: %d of %d, %v", len(facts), kept, err)
	}
}

// Check 4: a removal is a remember call, so it meets exactly the approval a save meets in
// every approval mode; there is no second tool or path for it.
func TestARemovalMeetsTheSaveApprovalPath35h(t *testing.T) {
	for _, mode := range []string{config.ApprovalModeOff, config.ApprovalModeBoundaryOnly, config.ApprovalModeMutating, config.ApprovalModeAll} {
		cfg := config.Defaults(t.TempDir())
		cfg.Approval.Mode = mode
		gate := NewGate(nil, func() config.Config { return cfg })
		registry, manager, chat := rememberRig35h(t, config.DefaultMemoryMaxTokens)
		save := map[string]any{"note": "Approval fixture", "scope": "user", "subject": "Fixture", "fact": "Approval"}
		if outcome := registry.CallDetailed(t.Context(), chat, "remember", save); !outcome.OK {
			t.Fatal(outcome.Content)
		}
		removal := map[string]any{"scope": "user", "reference": referenceOf35h(t, manager, chat, "Approval fixture")}
		effects := tools.New(tools.NewRemember(manager, events.NewBus()))
		if gate.required("remember") != (mode == config.ApprovalModeAll) || effects.Effect("remember", removal) != effects.Effect("remember", save) {
			t.Fatalf("%s: removal and save differ at the gate", mode)
		}
	}
}
