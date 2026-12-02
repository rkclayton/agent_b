package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstructionsAncestorOrderFallbackCapAndLazySubdir(t *testing.T) {
	root := t.TempDir()
	bound := filepath.Join(root, "repo")
	sub := filepath.Join(bound, "src")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "AGENTS.md"), "root rule")
	write(filepath.Join(bound, "AGENTS.md"), strings.Repeat("x", InstructionLimit+20))
	write(filepath.Join(bound, "CLAUDE.md"), "ignored fallback")
	write(filepath.Join(sub, "CLAUDE.md"), "lazy rule")

	initial, err := LoadInstructions(bound, "")
	if err != nil {
		t.Fatal(err)
	}
	rootAt, repoAt := strings.Index(initial.Block, filepath.Join(root, "AGENTS.md")), strings.Index(initial.Block, filepath.Join(bound, "AGENTS.md"))
	if rootAt < 0 || repoAt <= rootAt {
		t.Fatalf("ancestor order: %q", initial.Block[:min(len(initial.Block), 200)])
	}
	if strings.Contains(initial.Block, "ignored fallback") || len(initial.Notes) != 1 {
		t.Fatalf("fallback notes: %+v", initial.Notes)
	}
	// Item 2sq: the counted prefix is present and ends with an explicit pointer.
	if !strings.Contains(initial.Block, "xxxx") || !strings.Contains(initial.Block, "cut at 2000 tokens; read the rest at") {
		t.Fatalf("cap pointer: %q", initial.Block)
	}

	lazy, err := LoadInstructions(bound, sub)
	if err != nil {
		t.Fatal(err)
	}
	if len(lazy.Files) != 1 || !strings.HasSuffix(lazy.Files[0], filepath.Join("src", "CLAUDE.md")) || !strings.Contains(lazy.Block, "lazy rule") {
		t.Fatalf("lazy=%+v", lazy)
	}
}

func TestInstructionReadOrderPrefersAgentBThenAgentsThenClaude(t *testing.T) {
	root := t.TempDir()
	for _, item := range []struct{ name, body string }{{"AGENT_B.md", "agent b"}, {"AGENTS.md", "agents"}, {"CLAUDE.md", "claude"}} {
		if err := os.WriteFile(filepath.Join(root, item.name), []byte(item.body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := LoadInstructions(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Files) != 1 || filepath.Base(loaded.Files[0]) != "AGENT_B.md" || !strings.Contains(loaded.Block, "agent b") || strings.Contains(loaded.Block, "agents") || strings.Contains(loaded.Block, "claude") {
		t.Fatalf("loaded=%+v", loaded)
	}
	if !strings.Contains(strings.Join(loaded.Notes, "\n"), "AGENT_B.md used") {
		t.Fatalf("notes=%v", loaded.Notes)
	}
	if err := os.Remove(filepath.Join(root, "AGENT_B.md")); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadInstructions(root, "")
	if err != nil || filepath.Base(loaded.Files[0]) != "AGENTS.md" {
		t.Fatalf("fallback=%+v err=%v", loaded, err)
	}
	if err := os.Remove(filepath.Join(root, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadInstructions(root, "")
	if err != nil || filepath.Base(loaded.Files[0]) != "CLAUDE.md" || !strings.Contains(loaded.Block, "claude") {
		t.Fatalf("claude fallback=%+v err=%v", loaded, err)
	}
}
