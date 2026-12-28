package chatstore

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceHeadingsSurviveRestartAndRemovalOnlyRemovesHeading(t *testing.T) {
	root := t.TempDir()
	project := t.TempDir()
	file := filepath.Join(project, "chat-file.txt")
	if err := os.WriteFile(file, []byte("preserved"), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy := []byte(`{"version":1,"categories":[{"id":"pinned","name":"Pinned"},{"id":"legacy","name":"Clients"}],"chats":{"s1":{"in":["pinned","legacy"]}}}`)
	if err := os.WriteFile(filepath.Join(root, categoriesFile), legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	key := WorkspaceKey(project)
	seed := map[string]string{key: project}
	assert := func(store *Store, key, value string, want int) {
		t.Helper()
		headings, err := store.WorkspaceHeadings(seed, key, value)
		if err != nil || len(headings) != want {
			t.Fatalf("headings=%v error=%v; want %d entries", headings, err, want)
		}
	}
	assert(New(root), "", "", 1)
	assert(New(root), key, "", 0)
	assert(New(root), "", "", 0)
	if content, err := os.ReadFile(file); err != nil || string(content) != "preserved" {
		t.Fatalf("project file=%q error=%v", content, err)
	}
	assert(New(root), key, project, 1)
	assert(New(root), "", "", 1)
	if content, err := os.ReadFile(filepath.Join(root, categoriesFile)); err != nil || string(content) != string(legacy) {
		t.Fatalf("legacy memberships changed: %q error=%v", content, err)
	}
}
