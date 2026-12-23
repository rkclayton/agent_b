//go:build linux || darwin

package credential

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxCredentialFilePermissions(t *testing.T) {
	root := t.TempDir()
	store, err := NewNamed(root, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write([]byte("fixture-value")); err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct {
		path string
		mode os.FileMode
	}{{root, 0700}, {store.Path(), 0600}} {
		info, err := os.Stat(target.path)
		if err != nil || info.Mode().Perm() != target.mode {
			t.Fatalf("incorrect permissions: %v", err)
		}
	}
	got, err := store.Read()
	if err != nil || string(got) != "fixture-value" {
		t.Fatal("credential did not round trip", err)
	}
	if err := store.Clear(); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "fixture-link-target")
	if err := os.WriteFile(other, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, store.Path()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(); err == nil {
		t.Fatal("credential followed a symlink")
	}
}
