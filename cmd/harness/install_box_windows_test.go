//go:build windows

package main

import (
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

// 30k: the installer counts an update done only when it sees the new version's window.
// The window is made on a desktop of this test's own, so nothing appears on his screen.
func TestVisibleWindowOfSeesOnlyAShownTopLevelWindow30k(t *testing.T) {
	defer privateDialogDesktop(t, "agentb-30k-window-proof")()
	if visibleWindowOf(os.Getpid()) {
		t.Fatal("a window was seen before any was made")
	}
	hidden := createStartupFailureWindow("fixture", "report", false)
	if hidden == 0 {
		t.Fatal("the fixture window was not made")
	}
	if visibleWindowOf(os.Getpid()) {
		t.Fatal("a hidden window counted as open")
	}
	procShowWindow.Call(hidden, swShowNormal)
	if !visibleWindowOf(os.Getpid()) {
		t.Fatal("a shown top-level window was not seen")
	}
	procDestroyWindow.Call(hidden)
}

func windowsCurrentThreadID() uint32 {
	id, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetCurrentThreadId").Call()
	return uint32(id)
}

func privateDialogDesktop(t *testing.T, nameText string) func() {
	t.Helper()
	runtime.LockOSThread()

	createDesktop, setThreadDesktop, closeDesktop := user32.NewProc("CreateDesktopW"), user32.NewProc("SetThreadDesktop"), user32.NewProc("CloseDesktop")
	getThreadDesktop := user32.NewProc("GetThreadDesktop")
	previous, _, _ := getThreadDesktop.Call(uintptr(windowsCurrentThreadID()))
	name, _ := syscall.UTF16PtrFromString(nameText)
	desktop, _, err := createDesktop.Call(uintptr(unsafe.Pointer(name)), 0, 0, 0, 0x01ff, 0)
	if desktop == 0 {
		runtime.UnlockOSThread()
		t.Skipf("no private desktop here: %v", err)
	}

	if ok, _, err := setThreadDesktop.Call(desktop); ok == 0 {
		closeDesktop.Call(desktop)
		runtime.UnlockOSThread()
		t.Skipf("this thread cannot move to a private desktop: %v", err)
	}

	return func() {
		setThreadDesktop.Call(previous)
		closeDesktop.Call(desktop)
		runtime.UnlockOSThread()
	}
}
