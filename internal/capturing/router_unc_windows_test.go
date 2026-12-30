//go:build windows

package capturing

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"golang.org/x/sys/windows"
	"harness/internal/testdrive"
)

func lockRouteCSV(t *testing.T, path string) func() {
	t.Helper()
	if err := os.WriteFile(path, []byte("vendor,capture_id\n"), 0600); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	unlock := sync.OnceFunc(func() { _ = windows.CloseHandle(handle) })
	t.Cleanup(unlock)
	return unlock
}

func TestCaptureRouterFolderOnUNCAndMappedDrive770(t *testing.T) {
	c := routerFixture(t)
	folder := filepath.Join(t.TempDir(), "capture-target")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	unc := testdrive.UnderShare(folder)
	drive := testdrive.Network(t, testdrive.LoopbackShare)
	mapped := filepath.Join(drive, folder[len(filepath.VolumeName(folder)):])
	for _, path := range []string{unc, mapped} {
		if target, reason := c.routeFolder(path); target == "" || reason != "" {
			t.Fatalf("a live share was rejected: %s", reason)
		}
	}
	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{unc, mapped} {
		if target, reason := c.routeFolder(path); target != "" || reason == "" {
			t.Fatal("the absent share did not report an unavailable folder")
		}
	}
}
