package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectCommandRetryKeepsMeaningfulDifferences(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "verify-picker.ps1")
	if err := os.WriteFile(target, []byte("exit 7"), 0o600); err != nil {
		t.Fatal(err)
	}
	scope := commandExecutionScope(root, "shell", "fixture-actor")
	key, name := retryOperation("powershell -NoProfile -File './verify-picker.ps1' -Fixture small", root, scope)
	if name != "verify-picker.ps1" {
		t.Fatalf("target = %q", name)
	}
	for _, command := range []string{
		"pwsh -NoLogo -NonInteractive -File verify-picker.ps1 -Fixture small",
		"& \"./verify-picker.ps1\" -Fixture small",
		"./verify-picker.ps1 -Fixture small",
	} {
		if repeat, _ := retryOperation(command, root, scope); repeat != key {
			t.Errorf("equivalent command %q gave a different retry key", command)
		}
	}
	for _, command := range []string{
		"./verify-picker.ps1 -Fixture large",
		"./verify-connection.ps1 -Fixture small",
		"./verify-picker.ps1 -Fixture small; echo side-effect",
		"verify-picker.ps1 -Fixture small",
	} {
		if changed, _ := retryOperation(command, root, scope); changed == key {
			t.Errorf("distinct command %q shared the retry key", command)
		}
	}
	if other, _ := retryOperation("./verify-picker.ps1 -Fixture small", root, commandExecutionScope(root, "shell", "other-actor")); other == key {
		t.Fatal("two shell actors shared a retry key")
	}
	if err := os.WriteFile(target, []byte("exit 70"), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, _ := retryOperation("./verify-picker.ps1 -Fixture small", root, scope); changed == key {
		t.Fatal("changing the target did not invalidate its retry key")
	}
	first := retryDiagnostic("exit=7, elapsed=500ms\nstderr:\npicker did not open")
	second := retryDiagnostic("exit=7, elapsed=800ms\noffset=900\npicker did not open")
	different := retryDiagnostic("exit=7, elapsed=800ms\npicker opened but did not close")
	if first == "" || first != second || first == different {
		t.Fatal("diagnostics did not retain the meaningful failure")
	}
}

func TestVerifiedProjectPrerequisiteStaysScopedAndCanBeRemoved(t *testing.T) {
	remember, _, chat, base := memoryTools(t)
	registry := New(remember)
	root := chat.Workspace
	if err := os.MkdirAll(filepath.Join(root, "tools"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := remember.Call(ctx, chat, map[string]any{"note": "Use tools/picker.ps1 for this project", "scope": "repository"}); err != nil {
		t.Fatal(err)
	}
	actor := commandExecutionScope(root, "shell", "fixture-actor")
	outcome := CommandOutcome{RetryTarget: "picker.ps1", RetryScope: actor}
	if text, evidence := registry.CommandProjectGuidance(chat, outcome); !strings.Contains(text, "Project note to verify") || evidence != "" {
		t.Fatalf("prior guidance = %q, %q", text, evidence)
	}
	if _, err := remember.Call(ctx, chat, map[string]any{"note": "", "verified_evidence": "latest"}); err == nil {
		t.Fatal("a claim with no verification was saved")
	}
	target := filepath.Join(root, "tools", "picker.ps1")
	if err := os.WriteFile(target, []byte("exit 0"), 0o600); err != nil {
		t.Fatal(err)
	}
	proof := verifiedProjectCommand("./tools/picker.ps1", root, actor)
	if proof == nil || verifiedProjectCommand("picker", root, actor) != nil {
		t.Fatal("explicit and PATH proof were not distinguished")
	}
	proof.Evidence = "verified-result"
	chat.NoteProjectVerification(*proof)
	if text, err := remember.Call(ctx, chat, map[string]any{"note": "", "verified_evidence": "latest"}); err != nil || !strings.Contains(text, proof.Evidence) {
		t.Fatalf("save = %q, %v", text, err)
	}
	chat.ID = "reopened"
	if text, evidence := registry.CommandProjectGuidance(chat, outcome); !strings.Contains(text, "Verified project prerequisite") || evidence != proof.Evidence {
		t.Fatalf("reopened guidance = %q, %q", text, evidence)
	}
	other := filepath.Join(base, "other")
	chat.Workspace = other
	if text, _ := registry.CommandProjectGuidance(chat, outcome); text != "" {
		t.Fatalf("another project received %q", text)
	}
	chat.Workspace = root
	outcome.RetryScope = commandExecutionScope(root, "shell", "different-actor")
	if text, _ := registry.CommandProjectGuidance(chat, outcome); strings.Contains(text, "Verified") {
		t.Fatalf("another execution context received %q", text)
	}
	outcome.RetryScope = actor
	if err := os.WriteFile(target, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if text, _ := registry.CommandProjectGuidance(chat, outcome); strings.Contains(text, "Verified") {
		t.Fatalf("a changed tool kept its verification: %q", text)
	}
	facts, err := remember.memory.Facts(chat.OwnerIDCopy(), root, false)
	if err != nil {
		t.Fatal(err)
	}
	var reference string
	for _, fact := range facts {
		if fact.Verification != nil {
			reference = fact.Reference
		}
	}
	if reference == "" {
		t.Fatal("the saved proof was not inspectable by reference")
	}
	if text, err := remember.Call(ctx, chat, map[string]any{"note": "", "reference": reference}); err != nil || !strings.Contains(text, "removed") {
		t.Fatalf("remove = %q, %v", text, err)
	}
}
