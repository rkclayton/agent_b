//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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

// showInstallFailure keeps the reason and the log's place under the dialog's own Details.
func showInstallFailure(instruction, action, detail string) {
	if _, _, err := taskDialog("Agent_b", instruction, action, detail, false, nil); err != nil {
		showInstallBox("Agent_b", instruction+"\n\n"+action+"\n\n"+detail, messageBoxIconError)
	}
}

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

const (
	taskUninstall         = 100
	taskCancel            = 2
	taskOK                = 1
	taskClickButton       = 0x400 + 102
	taskClickVerification = 0x400 + 113
	uninstallComplete     = "Agent_b has been uninstalled"
	uninstallKept         = "Your chats and settings are still on this PC. They'll be there if you install Agent_b again."
	uninstallDeleted      = "Your chats, memory, settings and logs have been deleted from this PC."
)

func confirmUninstall(data, workspace string, exercise func(uintptr)) (bool, bool, error) {
	folders := data
	if workspace != "" {
		folders += "\r\n" + workspace
	}
	button, checked, err := taskDialog("Uninstall Agent_b", "Uninstall Agent_b?", "Agent_b will be removed from this PC. Your chats, memory and settings are kept unless you choose to delete them. Folders you picked for chats are never touched.", folders, true, exercise)
	return button == taskUninstall, button == taskUninstall && checked, err
}

func uninstallNotice(instruction, content, detail string) {
	if _, _, err := taskDialog("Uninstall Agent_b", instruction, content, detail, false, nil); err != nil {
		showInstallBox("Uninstall Agent_b", strings.TrimSpace(instruction+"\n\n"+content+"\n\n"+detail), 0x40)
	}
}

// The activation context applies only to the thread calling the uninstall dialog.
func activateTaskControls() (func(), error) {
	const manifest = `<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0"><dependency><dependentAssembly><assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/></dependentAssembly></dependency></assembly>`
	file, err := os.CreateTemp("", "agentb-controls-*.manifest")
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.WriteString(manifest)
	closeErr := file.Close()
	if writeErr != nil {
		return nil, writeErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	path, _ := syscall.UTF16PtrFromString(file.Name())
	config := struct {
		Size, Flags                      uint32
		Source                           *uint16
		Architecture, Language           uint16
		Directory, Resource, Application *uint16
		Module                           uintptr
	}{Source: path}
	config.Size = uint32(unsafe.Sizeof(config))
	kernel := syscall.NewLazyDLL("kernel32.dll")
	handle, _, err := kernel.NewProc("CreateActCtxW").Call(uintptr(unsafe.Pointer(&config)))
	if handle == ^uintptr(0) {
		return nil, err
	}
	release := kernel.NewProc("ReleaseActCtx")
	var cookie uintptr
	if ok, _, err := kernel.NewProc("ActivateActCtx").Call(handle, uintptr(unsafe.Pointer(&cookie))); ok == 0 {
		release.Call(handle)
		return nil, err
	}
	return func() {
		kernel.NewProc("DeactivateActCtx").Call(0, cookie)
		release.Call(handle)
	}, nil
}

func taskDialog(title, instruction, content, detail string, confirm bool, exercise func(uintptr)) (int32, bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	deactivate, err := activateTaskControls()
	if err != nil {
		return 0, false, err
	}
	defer deactivate()
	controls, err := syscall.LoadDLL("comctl32.dll")
	if err != nil {
		return 0, false, err
	}
	defer controls.Release()
	dialog, err := controls.FindProc("TaskDialogIndirect")
	if err != nil {
		return 0, false, err
	}
	icon := iconForSize(48, 48)
	if icon != 0 {
		defer user32.NewProc("DestroyIcon").Call(uintptr(icon))
	}

	var pinned runtime.Pinner
	defer pinned.Unpin()
	ptr := func(text string) uintptr {
		if text == "" {
			return 0
		}
		value, err := syscall.UTF16PtrFromString(text)
		if err != nil {
			return 0
		}
		pinned.Pin(value)
		return uintptr(unsafe.Pointer(value))
	}
	appendPtr := func(buf []byte, value uintptr) []byte {
		if strconv.IntSize == 32 {
			return binary.LittleEndian.AppendUint32(buf, uint32(value))
		}
		return binary.LittleEndian.AppendUint64(buf, uint64(value))
	}
	var buttons []byte
	var buttonsPtr uintptr
	var verification uintptr
	var common, count, defaultButton uint32 = 1, 0, taskOK
	if confirm {
		buttons = appendPtr(binary.LittleEndian.AppendUint32(nil, taskUninstall), ptr("Uninstall"))
		pinned.Pin(&buttons[0])
		buttonsPtr = uintptr(unsafe.Pointer(&buttons[0]))
		common, count, defaultButton = 8, 1, taskCancel
		verification = ptr("Also delete my chats, memory, settings and logs")
	}
	var callback, callbackData uintptr
	flags := uint32(0x2 | 0x8) // TDF_USE_HICON_MAIN | TDF_ALLOW_DIALOG_CANCELLATION
	if exercise != nil {
		flags |= 0x800 // TDF_CALLBACK_TIMER
		callback = uninstallExercise
		callbackData = uninstallExerciseID.Add(1)
		uninstallExercises.Store(callbackData, exercise)
		defer uninstallExercises.Delete(callbackData)
	}
	var config []byte
	dword := func(v uint32) { config = binary.LittleEndian.AppendUint32(config, v) }
	pointer := func(v uintptr) { config = appendPtr(config, v) }
	// TASKDIALOGCONFIG and TASKDIALOG_BUTTON are packed to one-byte alignment.
	dword(0)
	pointer(0)
	pointer(0)
	dword(flags)
	dword(common)
	pointer(ptr(title))
	pointer(uintptr(icon))
	pointer(ptr(instruction))
	pointer(ptr(content))
	dword(count)
	pointer(buttonsPtr)
	dword(defaultButton)
	dword(0)
	pointer(0)
	dword(0)
	pointer(verification)
	pointer(ptr(detail))
	pointer(ptr("Hide details"))
	pointer(ptr("Show details"))
	pointer(0)
	pointer(0)
	pointer(callback)
	pointer(callbackData)
	dword(0)
	binary.LittleEndian.PutUint32(config, uint32(len(config)))
	var button, checked int32
	hr, _, _ := dialog.Call(uintptr(unsafe.Pointer(&config[0])), uintptr(unsafe.Pointer(&button)), 0, uintptr(unsafe.Pointer(&checked)))
	if int32(hr) < 0 {
		return 0, false, fmt.Errorf("task dialog failed (0x%08x)", uint32(hr))
	}
	return button, checked != 0, nil
}

var (
	uninstallExercises  sync.Map
	uninstallExerciseID atomic.Uintptr
	uninstallExercise   = syscall.NewCallback(func(hwnd, notification, _, _, data uintptr) uintptr {
		if notification == 4 { // TDN_TIMER fires after the dialog is displayed.
			if exercise, ok := uninstallExercises.LoadAndDelete(data); ok {
				exercise.(func(uintptr))(hwnd)
			}
		}
		return 0
	})
)
