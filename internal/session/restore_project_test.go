package session

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	workspaceinfo "harness/internal/workspace"
)

func TestRestoreDoesNotWaitForIncidentalProject(t *testing.T) {
	root := t.TempDir()
	selected := filepath.Join(root, "selected")
	reference := filepath.Join(root, "reference")
	for _, folder := range []string{selected, reference} {
		if err := os.MkdirAll(filepath.Join(folder, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Folder selection journals the canonical location. The Windows runner's
	// temporary directory can use a short path spelling or an alias.
	bound, refusal := RepositoryRegistration("", selected)
	if refusal != "" {
		t.Fatal(refusal)
	}
	selected = bound
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("ancestor fixture rule"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reference, "AGENTS.md"), []byte("unrelated fixture rule"), 0o600); err != nil {
		t.Fatal(err)
	}
	writers, err := events.NewWriters(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	connection := config.Connection{ID: "fixture-model", Context: config.Context{NCtx: 32768}}
	cfg := config.Config{Agents: []config.Agent{{Name: "Fixture", B: connection.ID}}}
	registry := NewRegistry(events.NewBus(), writers, func(string) (*config.Connection, bool) { return &connection, true }, 1, func() config.Config { return cfg })
	registry.SetWorkspaceManager(workspaceinfo.New(t.TempDir(), nil))
	blocked, release := make(chan struct{}), make(chan struct{})
	registry.SetMemoryLoader(func(_ context.Context, folder, _ string) (string, string, error) {
		if folder == reference {
			close(blocked)
			<-release
		}
		if folder == selected {
			return "selected fixture memory", "fixture-notes", nil
		}
		return "", "", nil
	})
	saved := Snapshot{ID: "s1", AgentID: "fixture", ConnectionID: connection.ID, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), WorkspaceDir: selected, Runnable: true, Run: RunState{Status: "idle"}, ProjectRoots: []string{selected, reference}, ProjectContent: "legacy reference context"}
	type restoreResult struct {
		item *Session
		err  error
	}
	done := make(chan restoreResult, 1)
	go func() {
		item, err := registry.Restore(saved)
		done <- restoreResult{item, err}
	}()
	select {
	case <-blocked:
		listed := make(chan struct{})
		go func() { registry.ListEntries(); close(listed) }()
		select {
		case <-listed:
			t.Log("the unrelated list stayed responsive")
		case <-time.After(250 * time.Millisecond):
			t.Log("the unrelated list waited behind the project loader for at least 250 ms")
		}
		close(release)
		<-done
		t.Fatal("restoring chat history accessed incidental project memory")
	case result := <-done:
		close(release)
		if result.err != nil {
			t.Fatal(result.err)
		}
		got := result.item.Snapshot()
		if got.WorkspaceDir != selected || len(got.ProjectRoots) != 0 || got.ProjectContent != "" {
			t.Fatalf("display restore kept derived project context: workspace=%q roots=%v project=%q", got.WorkspaceDir, got.ProjectRoots, got.ProjectContent)
		}
		unavailable := filepath.Join(root, "temporarily-offline")
		if err := os.Rename(selected, unavailable); err != nil {
			t.Fatal(err)
		}
		if ok, _, _ := result.item.EnsureWorkspace(); ok || result.item.Snapshot().WorkspaceDir != selected {
			t.Fatal("the unavailable folder was silently replaced")
		}
		if err := os.Rename(unavailable, selected); err != nil {
			t.Fatal(err)
		}
		if ok, reason, _ := result.item.EnsureWorkspace(); !ok {
			t.Fatalf("selected folder did not recover: %s", reason)
		}
		instructions, prepared, err := result.item.PrepareProject()
		if err != nil || !prepared || !strings.Contains(instructions.Block, "ancestor fixture rule") || strings.Contains(instructions.Block, "unrelated fixture rule") {
			t.Fatalf("recovered instructions: prepared=%t err=%v %q", prepared, err, instructions.Block)
		}
		if result.item.MemoryFolder() != selected || result.item.WorkspaceMemory() != "selected fixture memory" {
			t.Fatal("recovered memory did not use the selected folder")
		}
	case <-time.After(5 * time.Second):
		close(release)
		<-done
		t.Fatal("chat restore did not complete")
	}
}
