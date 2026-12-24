//go:build windows

package main

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	startupFailureCopyID    = 1
	startupFailureRetryID   = 2
	startupFailureDetailsID = 3
	wmCommand               = 0x0111
	wmSetFont               = 0x0030
	wmCopy                  = 0x0301
	emSetSel                = 0x00B1
	wsChild                 = 0x40000000
	wsVisible               = 0x10000000
	wsVScroll               = 0x00200000
	wsBorder                = 0x00800000
	esMultiline             = 0x0004
	esReadOnly              = 0x0800
	esAutoVScroll           = 0x0040
	defaultGUIFont          = 17
)

var (
	procMoveWindow     = user32.NewProc("MoveWindow")
	procGetStockObject = syscall.NewLazyDLL("gdi32.dll").NewProc("GetStockObject")
)

const startupFailureHeight = 180

// retryStartup starts the same launch again once this process has let go of its files.
func retryStartup() {
	executable, err := os.Executable()
	if err != nil {
		return
	}
	command := exec.Command(executable, os.Args[1:]...)
	detachChild(command)
	_ = command.Start()
}

// showStartupFailure shows the failure window and returns when it is closed.
func showStartupFailure(message, report string) {
	hwnd := createStartupFailureWindow(message, report, true)
	if hwnd == 0 {
		showInstallBox("agent_b", message+"\n\n"+report, messageBoxIconError)
		return
	}
	var next windowMessage
	for {
		result, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&next)), 0, 0, 0)
		if int32(result) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&next)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&next)))
	}
}

// createStartupFailureWindow builds the window: the plain sentence with its action,
// Try again, and Details, which opens the report in a read-only box with Copy. Shown is false only in its test, which never puts it
// on the screen.
func createStartupFailureWindow(message, report string, shown bool) uintptr {
	runtime.LockOSThread()
	className, _ := syscall.UTF16PtrFromString("Agent_b-startup-failure")
	instance, _, _ := procGetModuleHandle.Call(0)
	var label, edit, retry, details, button uintptr
	open := false
	layout := func(hwnd uintptr) {
		var client struct{ left, top, right, bottom int32 }
		procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&client)))
		procMoveWindow.Call(label, 12, 12, uintptr(client.right-24), 56, 1)
		procMoveWindow.Call(retry, 12, 76, 88, 28, 1)
		procMoveWindow.Call(details, 108, 76, 80, 28, 1)
		procMoveWindow.Call(button, 196, 76, 80, 28, 1)
		procMoveWindow.Call(edit, 12, 116, uintptr(client.right-24), uintptr(max(client.bottom-128, 0)), 1)
	}
	procedure := syscall.NewCallback(func(hwnd, message, wParam, lParam uintptr) uintptr {
		switch message {
		case wmSize:
			if edit != 0 {
				layout(hwnd)
			}
		case wmCommand:
			if wParam&0xFFFF == startupFailureCopyID {
				procSendMessage.Call(edit, emSetSel, 0, ^uintptr(0))
				procSendMessage.Call(edit, wmCopy, 0, 0)
			}
			if wParam&0xFFFF == startupFailureDetailsID {
				open = !open
				// SetWindowPos, because the first ShowWindow of a process obeys how it was launched.
				show, height := uintptr(0x40), uintptr(460) // SWP_SHOWWINDOW
				if !open {
					show, height = 0x80, startupFailureHeight // SWP_HIDEWINDOW
				}
				for _, child := range []uintptr{edit, button} {
					procSetWindowPosDPI.Call(child, 0, 0, 0, 0, 0, 0x1|0x2|0x4|0x10|show)
				}
				procSetWindowPosDPI.Call(hwnd, 0, 0, 0, 640, height, 0x2|0x4) // SWP_NOMOVE | SWP_NOZORDER
			}
			if wParam&0xFFFF == startupFailureRetryID {
				retryStartup()
				procDestroyWindow.Call(hwnd)
			}
		case wmDestroy:
			procPostQuitMessage.Call(0)
		}
		result, _, _ := procDefWindowProc.Call(hwnd, message, wParam, lParam)
		return result
	})
	cursor, _, _ := procLoadCursor.Call(0, 32512)                                                                                                                     // IDC_ARROW
	class := wndClassEx{wndProc: procedure, instance: syscall.Handle(instance), className: className, cursor: syscall.Handle(cursor), background: syscall.Handle(16)} // COLOR_BTNFACE + 1
	class.size = uint32(unsafe.Sizeof(class))
	procUnregisterClass.Call(uintptr(unsafe.Pointer(className)), instance) // a second window needs its own procedure
	procRegisterClassEx.Call(uintptr(unsafe.Pointer(&class)))
	title, _ := syscall.UTF16PtrFromString("agent_b could not start")
	hwnd, _, _ := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(title)),
		wsOverlappedWindow, cwUseDefault, cwUseDefault, 640, startupFailureHeight, 0, 0, instance, 0)
	if hwnd == 0 {
		return 0
	}
	editClass, _ := syscall.UTF16PtrFromString("EDIT")
	text, _ := syscall.UTF16PtrFromString(report)
	edit, _, _ = procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(editClass)), uintptr(unsafe.Pointer(text)),
		wsChild|wsVScroll|wsBorder|esMultiline|esReadOnly|esAutoVScroll, 0, 0, 0, 0, hwnd, 0, instance, 0)
	buttonClass, _ := syscall.UTF16PtrFromString("BUTTON")
	control := func(class *uint16, caption string, style, id uintptr) uintptr {
		name, _ := syscall.UTF16PtrFromString(caption)
		child, _, _ := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(name)), wsChild|style, 0, 0, 0, 0, hwnd, id, instance, 0)
		return child
	}
	labelClass, _ := syscall.UTF16PtrFromString("STATIC")
	label = control(labelClass, message, wsVisible, 0)
	retry = control(buttonClass, "Try again", wsVisible, startupFailureRetryID)
	details = control(buttonClass, "Details", wsVisible, startupFailureDetailsID)
	button = control(buttonClass, "Copy", 0, startupFailureCopyID)
	font, _, _ := procGetStockObject.Call(defaultGUIFont)
	for _, child := range []uintptr{label, edit, retry, details, button} {
		procSendMessage.Call(child, wmSetFont, font, 1)
	}
	layout(hwnd)
	if shown {
		procShowWindow.Call(hwnd, swShowNormal)
		procShowWindow.Call(hwnd, swShowNormal)
	}
	return hwnd
}
