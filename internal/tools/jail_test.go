package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"harness/internal/quietproc"
	"harness/internal/session"
)

func TestJail(t *testing.T) {
	t.Run("symlink_escape_rejected", func(t *testing.T) {
		root, outside := t.TempDir(), t.TempDir()
		link := filepath.Join(root, "escape")
		if err := os.Symlink(outside, link); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		_, err := Resolve(root, filepath.Join("escape", "x.txt"))
		if err == nil || !strings.Contains(err.Error(), "outside the folder") {
			t.Fatalf("error %v", err)
		}
	})
	t.Run("junction_escape_rejected", func(t *testing.T) { // needs no privilege, so it never skips on Windows
		if runtime.GOOS != "windows" {
			t.Skip("junctions are Windows only")
		}
		root, outside := t.TempDir(), t.TempDir()
		link := filepath.Join(root, "escape")
		if out, err := quietproc.Quiet(exec.Command("cmd", "/c", "mklink", "/J", link, outside)).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, out)
		}
		_, err := Resolve(root, filepath.Join("escape", "x.txt"))
		if err == nil || !strings.Contains(err.Error(), "outside the folder") {
			t.Fatalf("error %v", err)
		}
	})
	t.Run("absolute_inside_accepted", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "dir", "x.txt")
		got, err := Resolve(root, path)
		if err != nil || !session.SamePath(got, path) {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("dotdot_stays_inside", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "dir"), 0o755); err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(root, "x.txt")
		got, err := Resolve(root, filepath.Join("dir", "..", "x.txt"))
		if err != nil || !session.SamePath(got, want) {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("os_authorized_path_does_not_probe_workspace_ancestors", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "workspace-that-does-not-exist")
		target := filepath.Join(t.TempDir(), "allowed.txt")
		got, err := resolvePath(root, target, false)
		if err != nil || got != filepath.Clean(target) {
			t.Fatalf("got %q, %v", got, err)
		}
	})
}

func TestNamedDownloadsUsesTheSystemKnownFolder2pi(t *testing.T) {
	want := filepath.Join(t.TempDir(), "redirected-downloads")
	prior := knownFolderPath
	knownFolderPath = func(name string) (string, bool) { return want, name == "downloads" }
	defer func() { knownFolderPath = prior }()
	got, err := resolvePath(t.TempDir(), "my Downloads", false)
	if err != nil || got != filepath.Clean(want) {
		t.Fatalf("resolved=%q err=%v", got, err)
	}
}
