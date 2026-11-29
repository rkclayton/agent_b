//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

// a failure early enough that there is no Setup page to show it gets
// a message box, because a process started from Explorer has no console to
// print to. MB_ICONERROR | MB_OK | MB_SETFOREGROUND, so it is seen.
const (
	messageBoxOK            = 0x00000000
	messageBoxIconError     = 0x00000010
	messageBoxSetForeground = 0x00010000
)

func showInstallFailure(title, message string) { showInstallBox(title, message, messageBoxIconError) }

// showInstallNotice is the same box with the information icon, for an outcome he should know.
func showInstallNotice(title, message string) { showInstallBox(title, message, 0x00000040) }

func showInstallBox(title, message string, icon uintptr) {
	user32 := syscall.NewLazyDLL("user32.dll")
	messageBox := user32.NewProc("MessageBoxW")
	titleUTF16, titleErr := syscall.UTF16PtrFromString(title)
	messageUTF16, messageErr := syscall.UTF16PtrFromString(message)
	if titleErr != nil || messageErr != nil {
		return
	}
	_, _, _ = messageBox.Call(
		0,
		uintptr(unsafe.Pointer(messageUTF16)),
		uintptr(unsafe.Pointer(titleUTF16)),
		uintptr(messageBoxOK|icon|messageBoxSetForeground),
	)
}

var (
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procGetWindow                = user32.NewProc("GetWindow")
)

// visibleWindowOf reports whether process pid owns a visible top-level window: the proof
// that an update he started ended with the new version in front of him (30k).
func visibleWindowOf(pid int) bool {
	found := false
	callback := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		var owner uint32
		procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&owner)))
		if int(owner) != pid {
			return 1
		}
		visible, _, _ := procIsWindowVisible.Call(hwnd)
		ownerWindow, _, _ := procGetWindow.Call(hwnd, 4) // GW_OWNER: a top-level window has none
		if visible != 0 && ownerWindow == 0 {
			found = true
			return 0
		}
		return 1
	})
	procEnumWindows.Call(callback, 0)
	return found
}
