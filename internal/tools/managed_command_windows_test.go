package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestManagedCommandKeepsItsDescendantInTheRun36z(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TEST_PIPE_ROLE_36Z", "parent")
	t.Setenv("TEST_PIPE_STOP_36Z", filepath.Join(dir, "stop"))
	output := newProcessWindow(processOutputLimit)
	process, err := startHarnessBackgroundProcess(os.Args[0], []string{"-test.run=^TestCommandReturnsWithInheritedOutput36z$"}, dir, output)
	if err != nil {
		t.Fatal(err)
	}
	defer process.KillTree()
	if code, err := process.Wait(); err != nil || code != 0 {
		t.Fatalf("wait returned %d, %v", code, err)
	}
	if !output.inheritedOutput {
		t.Fatal("missing inherited output notice")
	}
	owner := process.(*execShellProcess).managedTree()
	if !owner.active() {
		t.Fatal("background child lost at command exit")
	}
	var pid uint32
	captured, _, _ := output.Read(0)
	if _, err := fmt.Sscanf(captured, "parent finished child=%d", &pid); err != nil {
		t.Fatal(err)
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	process.KillTree()
	state, err := windows.WaitForSingleObject(handle, uint32((3*time.Second)/time.Millisecond))
	if err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("child survived run cleanup: %v %v", state, err)
	}
}
