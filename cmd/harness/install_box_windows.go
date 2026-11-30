//go:build windows

package main

import (
	"runtime"
	"sync"
	"syscall"
	"time"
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

var visibleWindowProbe struct {
	sync.Mutex
	pid   int
	found bool
}
var visibleWindowCallback = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
	var owner uint32
	procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&owner)))
	if int(owner) != visibleWindowProbe.pid {
		return 1
	}
	visible, _, _ := procIsWindowVisible.Call(hwnd)
	ownerWindow, _, _ := procGetWindow.Call(hwnd, 4) // GW_OWNER
	if visible != 0 && ownerWindow == 0 {
		visibleWindowProbe.found = true
		return 0
	}
	return 1
})

// visibleWindowOf enumerates the caller's desktop for a visible top-level window
// of pid. The callback is reused, including during startup polls.
func visibleWindowOf(pid int) bool {
	visibleWindowProbe.Lock()
	defer visibleWindowProbe.Unlock()
	visibleWindowProbe.pid, visibleWindowProbe.found = pid, false
	procEnumWindows.Call(visibleWindowCallback, 0)
	return visibleWindowProbe.found
}

// showInstallStatus owns a small non-activating window on the installer's desktop.
// Only the newest pending step needs a slot while Windows is drawing it.
func showInstallStatus(initial string) (func(string), func()) {
	updates := make(chan string, 1)
	stopping, done := make(chan struct{}), make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		class, _ := syscall.UTF16PtrFromString("STATIC")
		text, _ := syscall.UTF16PtrFromString(initial)
		const width, height = 340, 76
		metrics := user32.NewProc("GetSystemMetrics")
		screenWidth, _, _ := metrics.Call(0)
		screenHeight, _, _ := metrics.Call(1)
		hwnd, _, _ := procCreateWindowEx.Call(0x08000080, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(text)),
			0x80800001, (screenWidth-width)/2, (screenHeight-height)/2, width, height, 0, 0, 0, 0)
		if hwnd == 0 {
			return
		}
		defer procDestroyWindow.Call(hwnd)
		procShowWindow.Call(hwnd, 4) // SW_SHOWNOACTIVATE
		procUpdateWindow.Call(hwnd)
		peek := user32.NewProc("PeekMessageW")
		tick := time.NewTicker(40 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stopping:
				return
			case step := <-updates:
				if value, err := syscall.UTF16PtrFromString(step); err == nil {
					procSetWindowText.Call(hwnd, uintptr(unsafe.Pointer(value)))
				}
			case <-tick.C:
				var message windowMessage
				for {
					p := uintptr(unsafe.Pointer(&message))
					if available, _, _ := peek.Call(p, 0, 0, 0, 1); available == 0 {
						break
					}
					procTranslateMessage.Call(p)
					procDispatchMessage.Call(p)
				}
			}
		}
	}()
	set := func(step string) {
		select {
		case <-updates:
		default:
		}
		select {
		case updates <- step:
		default:
		}
	}
	var once sync.Once
	stop := func() { once.Do(func() { close(stopping); <-done }) }
	return set, stop
}
