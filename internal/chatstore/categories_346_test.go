package chatstore

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Item 346: categories are metadata only. A workspace assignment reaches every
// chat working there, older and future; a chat moved out of an inherited
// category keeps that as its exception; Pinned is a category; delete removes
// memberships and no chat; legacy pins and folders migrate once and no file
// moves.
func TestCategoriesAreOrganizationOnly346(t *testing.T) {
	root := t.TempDir()
	store := New(root)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pinnedPath, _ := store.Create("pinned-chat", "Pinned chat", now)
	if err := store.SetPinned("pinned-chat", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddFolder("", "Work"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddFolder("Work", "Clients"); err != nil {
		t.Fatal(err)
	}
	store.Create("legacy", "In a folder", now)
	if _, err := store.Move("legacy", "Work/Clients"); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(root, ToolResultsFolder), 0o700)
	entries, err := store.Scan()
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]string{}
	for _, entry := range entries {
		before[entry.Metadata.ID] = entry.Path
	}
	categories := store.Categories()
	if err := categories.MigrateLegacy(entries, root); err != nil {
		t.Fatal(err)
	}
	if err := categories.MigrateLegacy(entries, root); err != nil { // once
		t.Fatal(err)
	}
	app := WorkspaceKey(`C:\work\App`)
	other := WorkspaceKey(`D:\other\App`)
	workspaces := map[string]string{"pinned-chat": "", "legacy": "", "a1": app, "a2": app, "o1": other}
	view, err := categories.View(workspaces)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, category := range view.Categories {
		names[category.ID] = category.Name
	}
	if got := view.Memberships["pinned-chat"]; len(got) != 1 || got[0] != PinnedCategory {
		t.Fatalf("pin migrated: %v", got)
	}
	if got := view.Memberships["legacy"]; len(got) != 1 || names[got[0]] != "Work / Clients" {
		t.Fatalf("nested legacy folder: %v %v", got, names)
	}
	if len(view.Categories) != 2 {
		t.Fatalf("app-owned storage became a category: %v", view.Categories)
	}

	// a workspace assignment reaches older and future chats there; a same-named
	// folder elsewhere is untouched
	clients, err := categories.Assign(Assignment{Workspace: app, NewName: "Clients"})
	if err != nil {
		t.Fatal(err)
	}
	workspaces["future"] = app
	view, _ = categories.View(workspaces)
	for _, id := range []string{"a1", "a2", "future"} {
		if got := view.Memberships[id]; len(got) != 1 || got[0] != clients {
			t.Fatalf("%s: %v", id, got)
		}
	}
	if len(view.Memberships["o1"]) != 0 {
		t.Fatal("a same-named folder at another path joined")
	}

	// a single chat moved out of the inherited category is its exception
	archive, _ := categories.Create("Archive")
	if _, err := categories.Assign(Assignment{Chat: "a2", ChatWorkspace: app, From: clients, To: archive}); err != nil {
		t.Fatal(err)
	}
	view, _ = categories.View(workspaces)
	if got := view.Memberships["a2"]; len(got) != 1 || got[0] != archive {
		t.Fatalf("exception: %v", got)
	}
	if got := view.Memberships["a1"]; len(got) != 1 || got[0] != clients {
		t.Fatalf("an unrelated chat lost its membership: %v", got)
	}

	// a folder move transfers the workspace assignment
	if _, err := categories.Assign(Assignment{Workspace: app, From: clients, To: archive}); err != nil {
		t.Fatal(err)
	}
	view, _ = categories.View(workspaces)
	if got := view.Memberships["a1"]; len(got) != 1 || got[0] != archive {
		t.Fatalf("folder move: %v", got)
	}

	// Pinned behaves like any category, and deleting a category leaves chats
	if _, err := categories.Assign(Assignment{Chat: "o1", To: PinnedCategory}); err != nil {
		t.Fatal(err)
	}
	if err := categories.Delete(archive); err != nil {
		t.Fatal(err)
	}
	if err := categories.Delete(PinnedCategory); err == nil {
		t.Fatal("Pinned was deleted")
	}
	view, _ = categories.View(workspaces)
	if len(view.Memberships["a1"]) != 0 || len(view.Memberships["o1"]) != 1 {
		t.Fatalf("after delete: %v", view.Memberships)
	}
	after, _ := store.Scan()
	for _, entry := range after {
		if before[entry.Metadata.ID] != entry.Path {
			t.Fatalf("a chat moved: %s %s -> %s", entry.Metadata.ID, before[entry.Metadata.ID], entry.Path)
		}
	}
	if _, err := os.Stat(pinnedPath); err != nil {
		t.Fatal(err)
	}

	// survives reopen; a deleted chat's own memberships are pruned
	reopened := New(root).Categories()
	if err := reopened.Prune(map[string]bool{"pinned-chat": true, "legacy": true}); err != nil {
		t.Fatal(err)
	}
	view, _ = reopened.View(workspaces)
	if len(view.Memberships["pinned-chat"]) != 1 || len(view.Memberships["o1"]) != 0 {
		t.Fatalf("reopen and prune: %v", view.Memberships)
	}
}

// Engineering floor: the category list at a realistic full size — 2000 chats,
// 50 categories, 200 workspaces — resolves and takes one assignment quickly.
func TestCategoriesAtFullSize346(t *testing.T) {
	categories := New(t.TempDir()).Categories()
	workspaces := map[string]string{}
	ids := []string{}
	for index := range 50 {
		id, err := categories.Create(fmt.Sprintf("Category %d", index))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	for index := range 200 {
		if _, err := categories.Assign(Assignment{Workspace: fmt.Sprintf("c:/work/%d", index), To: ids[index%50]}); err != nil {
			t.Fatal(err)
		}
	}
	for index := range 2000 {
		chat := fmt.Sprintf("chat-%d", index)
		workspaces[chat] = fmt.Sprintf("c:/work/%d", index%200)
		if index%4 == 0 {
			if _, err := categories.Assign(Assignment{Chat: chat, To: ids[index%50]}); err != nil {
				t.Fatal(err)
			}
		}
	}
	started := time.Now()
	view, err := categories.View(workspaces)
	viewTook := time.Since(started)
	if err != nil || len(view.Memberships) != 2000 {
		t.Fatalf("view: %d %v", len(view.Memberships), err)
	}
	started = time.Now()
	if _, err := categories.Assign(Assignment{Chat: "chat-7", ChatWorkspace: "c:/work/7", From: ids[7], To: ids[8]}); err != nil {
		t.Fatal(err)
	}
	assignTook := time.Since(started)
	info, _ := os.Stat(categories.path)
	t.Logf("2000 chats, 50 categories, 200 workspaces: file %d bytes, view %s, one assignment %s", info.Size(), viewTook, assignTook)
	if viewTook > time.Second || assignTook > time.Second {
		t.Fatalf("too slow: view %s assign %s", viewTook, assignTook)
	}
}
