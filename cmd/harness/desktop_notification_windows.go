//go:build windows

package main

import (
	"errors"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"harness/internal/notifications"
)

const (
	wmDesktopNotice     = 0x8000 + 91
	ninBalloonHide      = 0x403
	ninBalloonTimeout   = 0x404
	ninBalloonUserClick = 0x405
	nimAdd              = 0
	nimModify           = 1
	nimDelete           = 2
	nifMessage          = 1
	nifIcon             = 2
	nifTip              = 4
	nifInfo             = 0x10
	niifInfo            = 1
	desktopNoticeID     = 1
	trayLeftButtonUp    = 0x0202
	trayRightButtonUp   = 0x0205
	trayContextMenu     = 0x007b
	trayOpenCommand     = 1
	trayExitCommand     = 2
)

type notifyIconData struct {
	Size                uint32
	Window              uintptr
	ID, Flags, Callback uint32
	Icon                syscall.Handle
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Timeout             uint32
	InfoTitle           [64]uint16
	InfoFlags           uint32
	GUID                guid
	BalloonIcon         syscall.Handle
}

var (
	shellNotifyIcon  = syscall.NewLazyDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	foregroundWindow = func() uintptr {
		value, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("GetForegroundWindow").Call()
		return value
	}
	desktopNotifyCall = func(command uintptr, data *notifyIconData) uintptr {
		value, _, _ := shellNotifyIcon.Call(command, uintptr(unsafe.Pointer(data)))
		return value
	}
	desktopNoticeIcon  = func() syscall.Handle { return iconForSize(systemMetric(smCXSmIcon), systemMetric(smCYSmIcon)) }
	desktopDestroyIcon = func(icon syscall.Handle) { syscall.NewLazyDLL("user32.dll").NewProc("DestroyIcon").Call(uintptr(icon)) }
	desktopNavigate    = func(window *hostWindow, link string) bool {
		if window.webview == nil {
			return false
		}
		target, err := syscall.UTF16PtrFromString(link)
		return err == nil && comCall(window.webview, 5, uintptr(unsafe.Pointer(target))) == 0
	}
	desktopActivate    = func(hwnd uintptr) { procSetForegroundWindow.Call(hwnd) }
	taskbarCreated     = registerTaskbarCreated()
	selectTrayCommand  = windowsTrayMenu
	procCreateMenu     = user32.NewProc("CreatePopupMenu")
	procAppendMenu     = user32.NewProc("AppendMenuW")
	procDestroyMenu    = user32.NewProc("DestroyMenu")
	procGetCursorPos   = user32.NewProc("GetCursorPos")
	procTrackPopupMenu = user32.NewProc("TrackPopupMenu")
	desktopNoticeState struct {
		sync.Mutex
		selected   string
		link       string
		navigation string
		window     uintptr
		icon       syscall.Handle
		added      bool
		activate   func()
		quit       func()
		firstHide  func()
	}
)

type desktopNotifier struct{}

func (desktopNotifier) Select(session string) {
	desktopNoticeState.Lock()
	desktopNoticeState.selected = session
	desktopNoticeState.Unlock()
}
func (desktopNotifier) Viewing(session string) bool {
	desktopNoticeState.Lock()
	selected := desktopNoticeState.selected
	desktopNoticeState.Unlock()
	hostWindowState.RLock()
	hwnd := hostWindowState.hwnd
	hostWindowState.RUnlock()
	foreground := foregroundWindow()
	return hwnd != 0 && foreground == hwnd && selected == session && isHostVisible(hwnd) && !isMinimized(hwnd)
}

// presenceIdle is how long without keyboard or mouse input the desktop still
// counts as being used (item 344). Only the time of the last input is read,
// never what was typed.
const presenceIdle = 2 * time.Minute

type lastInputInfo struct {
	Size uint32
	Time uint32
}

var (
	procGetLastInputInfo = syscall.NewLazyDLL("user32.dll").NewProc("GetLastInputInfo")
	procGetTickCount     = syscall.NewLazyDLL("kernel32.dll").NewProc("GetTickCount")
	// idleFor is the time since the last input on this session; a lock or a
	// failed read counts as idle.
	idleFor = func() time.Duration {
		info := lastInputInfo{Size: uint32(unsafe.Sizeof(lastInputInfo{}))}
		if ok, _, _ := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
			return presenceIdle
		}
		now, _, _ := procGetTickCount.Call()
		return time.Duration(uint32(now)-info.Time) * time.Millisecond
	}
)

// Attending: the window is in front (so not minimized and the session not
// locked), it shows this chat, and it was used within presenceIdle (item 344).
func (notifier desktopNotifier) Attending(session string) bool {
	return notifier.Viewing(session) && idleFor() < presenceIdle
}

func startDesktopTray(hwnd uintptr, activate, quit, firstHide func()) func() {
	if hwnd == 0 {
		return func() {}
	}
	desktopNoticeState.Lock()
	desktopNoticeState.window = hwnd
	desktopNoticeState.activate, desktopNoticeState.quit, desktopNoticeState.firstHide = activate, quit, firstHide
	added := addDesktopTrayLocked()
	desktopNoticeState.Unlock()
	if !added {
		recordWindowFate("system tray: Windows refused the icon")
	}
	return func() { stopDesktopTray(hwnd) }
}

func addDesktopTrayLocked() bool {
	if desktopNoticeState.icon == 0 {
		desktopNoticeState.icon = desktopNoticeIcon()
	}
	data := notifyIconData{Window: desktopNoticeState.window, ID: desktopNoticeID, Flags: nifMessage | nifIcon | nifTip, Callback: wmDesktopNotice, Icon: desktopNoticeState.icon}
	data.Size = uint32(unsafe.Sizeof(data))
	copy(data.Tip[:], utf16Units("agent_b", len(data.Tip)))
	desktopNoticeState.added = data.Icon != 0 && desktopNotifyCall(nimAdd, &data) != 0
	return desktopNoticeState.added
}

func (desktopNotifier) Show(notice notifications.DesktopNotice) error {
	desktopNoticeState.Lock()
	defer desktopNoticeState.Unlock()
	if !desktopNoticeState.added {
		return errors.New("agent_b system tray icon is unavailable")
	}
	data := notifyIconData{Window: desktopNoticeState.window, ID: desktopNoticeID, Flags: nifInfo, InfoFlags: niifInfo}
	data.Size = uint32(unsafe.Sizeof(data))
	copy(data.InfoTitle[:], utf16Units(notice.Title, len(data.InfoTitle)))
	copy(data.Info[:], utf16Units(notice.Body, len(data.Info)))
	if desktopNotifyCall(nimModify, &data) == 0 {
		return errors.New("Windows refused the notification")
	}
	desktopNoticeState.link = notice.Link
	return nil
}

func utf16Units(value string, limit int) []uint16 {
	units, _ := syscall.UTF16FromString(value)
	if len(units) > limit {
		units = units[:limit]
		units[limit-1] = 0
	}
	return units
}

func registerTaskbarCreated() uintptr {
	name, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	message, _, _ := user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(name)))
	return message
}

func trayHideReminder() (func(), bool) {
	desktopNoticeState.Lock()
	defer desktopNoticeState.Unlock()
	return desktopNoticeState.firstHide, desktopNoticeState.added
}

func handleDesktopTrayMessage(hwnd, message, wParam, lParam uintptr) bool {
	desktopNoticeState.Lock()
	if desktopNoticeState.window != hwnd || hwnd == 0 {
		desktopNoticeState.Unlock()
		return false
	}
	if taskbarCreated != 0 && message == taskbarCreated {
		desktopNoticeState.link = ""
		added := addDesktopTrayLocked()
		desktopNoticeState.Unlock()
		if !added {
			go recordWindowFate("system tray: Windows refused the icon after taskbar creation")
		}
		return true
	}
	if message != wmDesktopNotice || wParam != desktopNoticeID || !desktopNoticeState.added {
		desktopNoticeState.Unlock()
		return false
	}
	activate, quit := desktopNoticeState.activate, desktopNoticeState.quit
	callback := lParam & 0xffff
	if callback == ninBalloonUserClick {
		desktopNoticeState.navigation = desktopNoticeState.link
	}
	if callback == ninBalloonUserClick || callback == ninBalloonHide || callback == ninBalloonTimeout {
		desktopNoticeState.link = ""
	}
	desktopNoticeState.Unlock()
	switch callback {
	case ninBalloonUserClick, trayLeftButtonUp:
		activate()
	case trayContextMenu, trayRightButtonUp:
		switch selectTrayCommand(hwnd) {
		case trayOpenCommand:
			activate()
		case trayExitCommand:
			go quit()
		}
	}
	return true
}

func windowsTrayMenu(hwnd uintptr) uintptr {
	menu, _, _ := procCreateMenu.Call()
	if menu == 0 {
		return 0
	}
	defer procDestroyMenu.Call(menu)
	for _, entry := range []struct {
		id   uintptr
		name string
	}{{trayOpenCommand, "Open agent_b"}, {trayExitCommand, "Exit"}} {
		label, _ := syscall.UTF16PtrFromString(entry.name)
		if ok, _, _ := procAppendMenu.Call(menu, 0, entry.id, uintptr(unsafe.Pointer(label))); ok == 0 {
			return 0
		}
	}
	var cursor point
	if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&cursor))); ok == 0 {
		return 0
	}
	const rightButton, returnCommand, noNotify = 0x2, 0x100, 0x80
	desktopActivate(hwnd)
	command, _, _ := procTrackPopupMenu.Call(menu, rightButton|returnCommand|noNotify, uintptr(cursor.x), uintptr(cursor.y), 0, hwnd, 0)
	procPostMessage.Call(hwnd, 0, 0, 0) // Let the shell dismiss the menu on the next open.
	return command
}

func takeDesktopNoticeLink() string {
	desktopNoticeState.Lock()
	defer desktopNoticeState.Unlock()
	link := desktopNoticeState.navigation
	desktopNoticeState.navigation = ""
	return link
}

func stopDesktopTray(hwnd uintptr) {
	desktopNoticeState.Lock()
	defer desktopNoticeState.Unlock()
	if hwnd == 0 || desktopNoticeState.window != hwnd {
		return
	}
	if desktopNoticeState.added {
		data := notifyIconData{Window: hwnd, ID: desktopNoticeID}
		data.Size = uint32(unsafe.Sizeof(data))
		desktopNotifyCall(nimDelete, &data)
	}
	desktopNoticeState.added = false
	desktopNoticeState.window = 0
	desktopNoticeState.link, desktopNoticeState.navigation = "", ""
	desktopNoticeState.activate, desktopNoticeState.quit, desktopNoticeState.firstHide = nil, nil, nil
	if desktopNoticeState.icon != 0 {
		desktopDestroyIcon(desktopNoticeState.icon)
		desktopNoticeState.icon = 0
	}
}
