package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
)

func testManager(t *testing.T, baseDir, workspace string) *Manager {
	t.Helper()
	cfg := config.Defaults(workspace)
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "writer", OwnerID: "owner_00000000000000000000000000000001"})
	cfg.Memory.Dir = "memory"
	return New(baseDir, func() config.Config { return cfg }, func(context.Context, string, string) (int, error) {
		return 0, nil
	})
}

func TestSharedAndPrivateAgentMemory2s6(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Memory.Dir = "memory"
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "private", OwnerID: config.NewAgentOwnerID(), B: "local", Toolset: config.FullToolset(), Private: true}, config.Agent{Name: "other", B: "local", Toolset: config.FullToolset()})
	manager := New(root, func() config.Config { return cfg }, nil)
	if _, _, err := manager.NoteAgent("agent_b", "shared preference"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.NoteAgent("private", "private preference"); err != nil {
		t.Fatal(err)
	}
	private, _, err := manager.LoadAgent(context.Background(), "private", "")
	if err != nil || !strings.Contains(private, "shared preference") || !strings.Contains(private, "private preference") {
		t.Fatalf("private load=%q %v", private, err)
	}
	other, _, err := manager.LoadAgent(context.Background(), "other", "")
	if err != nil || !strings.Contains(other, "shared preference") || strings.Contains(other, "private preference") {
		t.Fatalf("other load=%q %v", other, err)
	}
	cfg.Agents[1].Private = false
	if _, err := os.Stat(manager.AgentPath("private")); err != nil {
		t.Fatal("unchecking moved private notes")
	}
	if err := manager.DeleteAgent("private"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(manager.AgentPath("private")); !os.IsNotExist(err) {
		t.Fatalf("private file survived delete: %v", err)
	}
}

func TestCanonicalWorkspaceMemoryKeyAndLegacyDefaultMigration(t *testing.T) {
	baseDir := t.TempDir()
	workspace := filepath.Join(baseDir, "MixedCaseWorkspace")
	manager := testManager(t, baseDir, workspace)
	canonical := manager.Path(workspace)
	if filepath.Separator == '\\' {
		alternate := strings.ToUpper(workspace)
		if got := manager.Path(alternate); !strings.EqualFold(filepath.Base(got), filepath.Base(canonical)) {
			t.Fatalf("case spelling changed key: %q vs %q", got, canonical)
		}
		clean, _ := filepath.Abs(workspace)
		legacySum := sha256.Sum256([]byte(filepath.Clean(clean)))
		legacy := filepath.Join(filepath.Dir(canonical), filepath.Base(clean)+"-"+hex.EncodeToString(legacySum[:4])+".md")
		if legacy != canonical {
			if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(legacy, []byte("- 2026-09-07 existing default memory\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := manager.Path(workspace); got != legacy {
				t.Fatalf("legacy migration path=%q want %q", got, legacy)
			}
			content, err := manager.Read(workspace)
			if err != nil || !strings.Contains(content, "existing default memory") {
				t.Fatalf("content=%q err=%v", content, err)
			}
		}
	}
	if _, _, err := manager.Note(workspace, "clear me"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Clear(workspace); err != nil {
		t.Fatal(err)
	}
	if content, err := manager.Read(workspace); err != nil || content != "" {
		t.Fatalf("after clear=%q err=%v", content, err)
	}
}

func TestReadReturnsNotedEntriesAcrossManagerRestart(t *testing.T) {
	baseDir := t.TempDir()
	workspace := filepath.Join(baseDir, "workspace")
	first := testManager(t, baseDir, workspace)
	if _, duplicate, err := first.Note(workspace, "run the full Go test suite"); err != nil || duplicate {
		t.Fatalf("Note() = duplicate %v, error %v", duplicate, err)
	}

	content, err := first.Read(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "- ") || !strings.Contains(content, " run the full Go test suite") {
		t.Fatalf("Read() = %q, want dated stored entry", content)
	}

	restarted := testManager(t, baseDir, workspace)
	afterRestart, err := restarted.Read(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if afterRestart != content {
		t.Fatalf("Read() after manager restart = %q, want %q", afterRestart, content)
	}
}

func TestReadEmptyStoreReturnsCleanly(t *testing.T) {
	baseDir := t.TempDir()
	workspace := filepath.Join(baseDir, "workspace")
	manager := testManager(t, baseDir, workspace)
	content, err := manager.Read(workspace)
	if err != nil || content != "" {
		t.Fatalf("Read() = %q, %v; want empty success", content, err)
	}
	if err := os.MkdirAll(filepath.Dir(manager.Path(workspace)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.Path(workspace), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	content, err = manager.Read(workspace)
	if err != nil || content != "" {
		t.Fatalf("Read() of empty file = %q, %v; want empty success", content, err)
	}
}

func TestPathAlwaysStaysInConfiguredMemoryDirectory(t *testing.T) {
	baseDir := t.TempDir()
	memoryDir := filepath.Join(baseDir, "memory")
	cfg := config.Defaults(baseDir)
	cfg.Memory.Dir = memoryDir
	manager := New(baseDir, func() config.Config { return cfg }, nil)

	for _, workspace := range []string{baseDir, filepath.Join(baseDir, "..", "outside"), filepath.VolumeName(baseDir) + string(filepath.Separator)} {
		path := manager.Path(workspace)
		relative, err := filepath.Rel(memoryDir, path)
		if err != nil {
			t.Fatal(err)
		}
		if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
			t.Fatalf("Path(%q) escaped memory directory: %q", workspace, path)
		}
	}
}

// Item 2mw (d): TWO CORRECTIONS DIFFERING ONLY IN CASE AND WHITESPACE ARE ONE NOTE.
// The duplicate check used to compare the remainder of the stored line against the
// incoming note, so either difference wrote a second copy of the same belief.
func TestACorrectionDifferingOnlyInCaseOrSpacingIsNotWrittenTwice(t *testing.T) {
	baseDir := t.TempDir()
	manager := testManager(t, baseDir, baseDir)

	first := "The installer refuses a workspace whose leaf it does not know [scope: user, run: r1]"
	if _, duplicate, err := manager.NoteAgent("coder", first); err != nil || duplicate {
		t.Fatalf("the first write was refused: duplicate=%v err=%v", duplicate, err)
	}
	for _, variant := range []string{
		"the installer refuses a workspace whose leaf it does not know [scope: user, run: r1]",
		"The  installer   refuses a workspace  whose leaf it does not know [scope: user, run: r1]",
		// And a different run saying the same thing is still the same thing.
		"The installer refuses a workspace whose leaf it does not know [scope: user, run: r9]",
	} {
		_, duplicate, err := manager.NoteAgent("coder", variant)
		if err != nil {
			t.Fatal(err)
		}
		if !duplicate {
			t.Errorf("a second copy was written for %q", variant)
		}
	}
	notes, err := manager.Notes(manager.SharedPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 {
		t.Fatalf("the layer holds %d notes: %v", len(notes), notes)
	}
	// (b): the provenance is provenance, not part of the note's words.
	if notes[0].Scope != "user" || notes[0].Run != "r1" {
		t.Errorf("provenance was not parsed: %+v", notes[0])
	}
	if strings.Contains(notes[0].Text, "scope") || strings.Contains(notes[0].Text, "[") {
		t.Errorf("the marker is inside the note's words: %q", notes[0].Text)
	}
}

func TestRemoveDatedAgentNotePreservesOtherNotes(t *testing.T) {
	root := t.TempDir()
	manager := testManager(t, root, root)
	first := "Prefer brief examples [scope: user]"
	second := "Keep the original units [scope: user]"
	for _, note := range []string{first, second} {
		if _, _, err := manager.NoteAgent("fixture", note); err != nil {
			t.Fatal(err)
		}
	}
	date := time.Now().UTC().Format("2006-01-02")
	removed, err := manager.RemoveAgent("fixture", date+" "+first)
	if err != nil || !removed {
		t.Fatalf("remove = %v, %v", removed, err)
	}
	body, err := manager.ReadAgent("fixture")
	if err != nil || strings.Contains(body, first) || !strings.Contains(body, second) {
		t.Fatalf("remaining notes = %q, %v", body, err)
	}
}

// Item 2mw (e): THE MACHINE LAYER is a third file loaded like the other two, and it
// reaches the prompt under its own heading rather than being mixed into the agent's.
func TestTheMachineLayerIsItsOwnGroupAndLoadsLikeTheOthers(t *testing.T) {
	baseDir := t.TempDir()
	manager := testManager(t, baseDir, baseDir)
	if _, _, err := manager.notePath(manager.MachinePath(), "the interpreters live under Program Files [scope: user, run: r2]"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.NoteAgent("coder", "the operator prefers short reports"); err != nil {
		t.Fatal(err)
	}
	block, path, err := manager.LoadMachine(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if path != manager.MachinePath() {
		t.Errorf("the machine layer loaded from %q", path)
	}
	if !strings.Contains(block, "this machine") || !strings.Contains(block, "Program Files") {
		t.Errorf("the machine layer has no heading of its own: %q", block)
	}
	// The two layers are separate files: writing one never touches the other.
	if agent, _ := manager.ReadAgent("coder"); strings.Contains(agent, "Program Files") {
		t.Errorf("a machine fact landed in the agent layer: %q", agent)
	}
	if machine, _ := manager.ReadMachine(); strings.Contains(machine, "short reports") {
		t.Errorf("an agent note landed in the machine layer: %q", machine)
	}
	if notes, err := manager.MachineNotes(); err != nil || len(notes) != 1 || notes[0].Run != "r2" {
		t.Fatalf("the machine layer does not list with its provenance: %+v %v", notes, err)
	}
}

// LayerPath is the only way a caller outside this package names a layer, so it refuses
// anything that is not a file directly inside the memory directory.
func TestALayerFileNameOutsideTheMemoryDirectoryIsRefused(t *testing.T) {
	baseDir := t.TempDir()
	manager := testManager(t, baseDir, baseDir)
	for _, bad := range []string{
		"", "   ", "harness.json", "machine", "sub/machine.md", `sub\machine.md`,
		"../harness.json", `..\harness.json`, `C:\Windows\win.ini`, "/etc/passwd",
		// A tombstone is not addressable: it is reached through its layer.
		"machine-removed.md",
	} {
		if _, err := manager.LayerPath(bad); err == nil {
			t.Errorf("LayerPath accepted %q", bad)
		}
	}
	got, err := manager.LayerPath("machine.md")
	if err != nil || got != manager.MachinePath() {
		t.Errorf("LayerPath(machine.md) = %q, %v", got, err)
	}
}

func TestPrivateMemoryRequiresProvenOwner367(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	owner := config.Agent{Name: "Writer", OwnerID: config.NewAgentOwnerID(), Private: true}
	cfg.Agents = append(cfg.Agents, owner)
	open := func() *Manager { return New(root, func() config.Config { return cfg }, nil) }
	m := open()
	if err := os.MkdirAll(m.Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(m.Dir(), "agent-writer.md")
	legacyNote := "- " + strings.Repeat("unattributed legacy text ", 15) + "\n"
	if err := os.WriteFile(legacy, []byte(legacyNote), 0600); err != nil {
		t.Fatal(err)
	}
	legacyRecords := filepath.Join(m.Dir(), "records", fmt.Sprintf("%x", sha256.Sum256([]byte("writer"))))
	if _, err := writeRecord(legacyRecords, "Unproven", "legacy record", "", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := m.MigrateRecords(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.NoteAgent("writer", "Proven private note"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SaveRecord("writer", "Proven", "Original", "", false); err != nil {
		t.Fatal(err)
	}
	cfg.Agents[1].Name = "Renamed"
	m = open()
	notes, _, err := m.LoadAgent(context.Background(), owner.OwnerID, "")
	index, indexErr := m.RecordIndex("renamed", "")
	if err != nil || indexErr != nil || !strings.Contains(notes, "Proven private note") || !strings.Contains(index, "Proven") || strings.Contains(notes+index, "Unproven") {
		t.Fatal(notes, index, err, indexErr)
	}
	cfg.Agents[1] = config.Agent{Name: "Writer", OwnerID: config.NewAgentOwnerID(), Private: true}
	m = open()
	for _, id := range []string{"writer", cfg.Agents[1].OwnerID, owner.OwnerID, ""} {
		notes, _, err := m.LoadAgent(context.Background(), id, "")
		index, indexErr := m.RecordIndex(id, "")
		if err != nil || indexErr != nil || strings.Contains(notes, "private note") || strings.Contains(notes, "legacy text") || index != "" {
			t.Fatal(id, notes, index, err, indexErr)
		}
	}
	inventory, err := m.OwnedAgentFiles("writer")
	if err != nil || inventory.Notes != 0 || inventory.Records != 0 {
		t.Fatal(inventory, err)
	}
	if _, _, err := m.DeleteOwnedAgentFiles(inventory); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(legacy); err != nil || string(b) != legacyNote {
		t.Fatal("legacy notes changed", err)
	}
	if p, err := openRecord(legacyRecords, "Unproven", 0); err != nil || p.Content != "legacy record" {
		t.Fatal("legacy record changed", err)
	}
}
func TestOwnedFilesRevalidateContents367(t *testing.T) {
	root := t.TempDir()
	m := testManager(t, root, root)
	if _, err := m.SaveRecord("writer", "Check", "original", "", false); err != nil {
		t.Fatal(err)
	}
	shown, err := m.OwnedAgentFiles("writer")
	if err != nil || shown.Records != 1 {
		t.Fatal(shown, err)
	}
	path, err := recordFile(m.recordsDir("writer"), "Check")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] = 'X'
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, count, err := m.DeleteOwnedAgentFiles(shown); err == nil || count != 0 {
		t.Fatal("changed record removed", count, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
