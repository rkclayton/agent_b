package modelinstall

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxInstalledProcessIdentity(t *testing.T) {
	root := t.TempDir()
	data, err := os.ReadFile("/bin/sleep")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "llama-server")
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	pid, err := startDetached(path, []string{"60"}, root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if process, err := claimInstalled(pid, Spec{Root: root, Executable: path}); err == nil {
			_ = process.stop()
		}
	}()
	spec := Spec{Root: root, Executable: path, Args: []string{"61"}}
	if process, err := claimInstalled(pid, spec); err == nil {
		process.release()
		t.Fatal("different launch arguments were accepted")
	}
	spec.Args = []string{"60"}
	process, err := claimInstalled(pid, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer process.release()
	if err := process.stop(); err != nil {
		t.Fatal(err)
	}
	if !process.exited() {
		t.Fatal("claimed process did not stop")
	}
}
