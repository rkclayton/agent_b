//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"harness/internal/notifications"
)

func TestWindowsCallbacksKeepIntegerParametersOutOfPointerSlots2p5(t *testing.T) {
	source, err := os.ReadFile("host_window_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	if strings.Contains(text, "func (w *hostWindow) windowProcedure(hwnd, message, wParam uintptr, lParam unsafe.Pointer)") ||
		strings.Contains(text, "func(hwnd, message, wParam uintptr, lParam unsafe.Pointer)") {
		t.Fatal("lParam is an integer for most window messages but is held in a pointer-typed callback slot")
	}
	for _, want := range []string{
		"func(this uintptr, iid unsafe.Pointer, object *uintptr)",
		"func(this, errorCode uintptr, result unsafe.Pointer)",
		"func(hwnd, message, wParam, lParam uintptr)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("callback inventory is missing %q", want)
		}
	}
}

// Item 2nm: "i still can't drag the bottom chat window all the way down to collapse the
// window ... i want to be able to shrink it down."
//
// W0 measured that the frame stated nothing: WM_GETMINMAXINFO was declared in this file
// and never answered, so the window carried Windows' own default track size. These are
// the two halves of the fix — the stated minimum, and the size being remembered.

// (b): the frame answers WM_GETMINMAXINFO with the minimum the page needs, and that
// number is the only clamp the window has.
func TestTheFrameStatesItsMinimum2nm(t *testing.T) {
	window := &hostWindow{}
	class, _ := syscall.UTF16PtrFromString("AgentBMinimumProbe")
	title, _ := syscall.UTF16PtrFromString("probe")
	instance, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	proc := syscall.NewCallback(func(hwnd, message, wParam, lParam uintptr) uintptr {
		if message == wmGetMinMaxInfo {
			return window.windowProcedure(hwnd, message, wParam, lParam)
		}
		result, _, _ := procDefWindowProc.Call(hwnd, message, wParam, lParam)
		return result
	})
	registration := wndClassEx{wndProc: proc, instance: syscall.Handle(instance), className: class}
	registration.size = uint32(unsafe.Sizeof(registration))
	if atom, _, _ := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&registration))); atom == 0 {
		t.Skip("the probe class could not be registered")
	}
	var away int32 = -32000
	offscreen := uintptr(uint32(away))
	// Off the screen and never shown: this measures the clamp, not the operator's
	// desktop, and the standing rule is that nothing takes his screen.
	hwnd, _, _ := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)),
		wsOverlappedWindow, offscreen, offscreen, 800, 600, 0, 0, instance, 0)
	if hwnd == 0 {
		t.Skip("the probe window could not be created")
	}
	defer procDestroyWindow.Call(hwnd)

	var info minMaxInfo
	procSendMessage.Call(hwnd, wmGetMinMaxInfo, 0, uintptr(unsafe.Pointer(&info)))
	wantX, wantY := hostMinimumTrack(hwnd)
	if info.minTrackSize.x != wantX || info.minTrackSize.y != wantY {
		t.Fatalf("the frame states %dx%d, not %dx%d", info.minTrackSize.x, info.minTrackSize.y, wantX, wantY)
	}
	// And the stated minimum is small: the complaint is that the window would not
	// shrink, so a "minimum" near the default size would be the same defect again.
	if hostMinWidth > 640 || hostMinHeight > 480 {
		t.Fatalf("the stated minimum %dx%d is not a minimum", hostMinWidth, hostMinHeight)
	}
}

func TestNativeTitleFollowsSwitchAndRenameOffscreen2sh(t *testing.T) {
	class, _ := syscall.UTF16PtrFromString("AgentBTitleProbe")
	title, _ := syscall.UTF16PtrFromString("Agent_b")
	instance, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	proc := syscall.NewCallback(func(hwnd, message, wParam, lParam uintptr) uintptr {
		result, _, _ := procDefWindowProc.Call(hwnd, message, wParam, lParam)
		return result
	})
	registration := wndClassEx{wndProc: proc, instance: syscall.Handle(instance), className: class}
	registration.size = uint32(unsafe.Sizeof(registration))
	if atom, _, _ := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&registration))); atom == 0 {
		t.Skip("the title probe class could not be registered")
	}
	var away int32 = -32000
	offscreen := uintptr(uint32(away))
	hwnd, _, _ := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), wsOverlappedWindow, offscreen, offscreen, 800, 600, 0, 0, instance, 0)
	if hwnd == 0 {
		t.Skip("the offscreen title probe window could not be created")
	}
	defer procDestroyWindow.Call(hwnd)
	hostWindowState.Lock()
	previous := hostWindowState.hwnd
	hostWindowState.hwnd = hwnd
	hostWindowState.Unlock()
	defer func() { hostWindowState.Lock(); hostWindowState.hwnd = previous; hostWindowState.Unlock() }()

	getWindowText := user32.NewProc("GetWindowTextW")
	readTitle := func() string {
		buffer := make([]uint16, 128)
		length, _, _ := getWindowText.Call(hwnd, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
		return syscall.UTF16ToString(buffer[:length])
	}
	for _, want := range []string{"Agent_b - Switched chat", "Agent_b - Renamed chat"} {
		if !requestHostWindowAction("title", want) {
			t.Fatalf("setting %q was refused", want)
		}
		if got := readTitle(); got != want {
			t.Fatalf("native title=%q want %q", got, want)
		}
	}
}

func stubDesktopTray(t *testing.T) (*[]uintptr, *int) {
	t.Helper()
	originalNotify, originalIcon, originalDestroy := desktopNotifyCall, desktopNoticeIcon, desktopDestroyIcon
	var commands []uintptr
	destroyed := 0
	desktopNotifyCall = func(command uintptr, data *notifyIconData) uintptr {
		if data.ID != desktopNoticeID || data.Size == 0 {
			t.Fatalf("notification data id=%d size=%d", data.ID, data.Size)
		}
		commands = append(commands, command)
		return 1
	}
	desktopNoticeIcon = func() syscall.Handle { return 0x44 }
	desktopDestroyIcon = func(syscall.Handle) { destroyed++ }
	t.Cleanup(func() {
		stopDesktopTray(0x2a)
		desktopNotifyCall, desktopNoticeIcon, desktopDestroyIcon = originalNotify, originalIcon, originalDestroy
	})
	return &commands, &destroyed
}

func TestDesktopNoticeSharesTheTrayIconWithoutTakingFocus(t *testing.T) {
	commands, destroyed := stubDesktopTray(t)
	activations := 0
	stop := startDesktopTray(0x2a, func() { activations++ }, func() {}, nil)
	link := "http://127.0.0.1:8790/chat?session=stand-in"
	for range 130 {
		if err := (desktopNotifier{}).Show(notifications.DesktopNotice{Title: "stand-in", Body: "finished", Link: link}); err != nil {
			t.Fatal(err)
		}
	}
	if activations != 0 || len(*commands) != 131 || (*commands)[0] != nimAdd || (*commands)[130] != nimModify {
		t.Fatalf("notifications drew or activated a second icon: calls=%v activate=%d", *commands, activations)
	}
	handleDesktopTrayMessage(0x2a, wmDesktopNotice, desktopNoticeID, ninBalloonUserClick)
	if activations != 1 || takeDesktopNoticeLink() != link {
		t.Fatal("click did not activate the app and deliver the notification link")
	}
	for _, cause := range []uintptr{ninBalloonHide, ninBalloonTimeout} {
		handleDesktopTrayMessage(0x2a, wmDesktopNotice, desktopNoticeID, cause)
	}
	if len(*commands) != 131 || *destroyed != 0 {
		t.Fatal("dismissing a notification removed the persistent icon")
	}
	stop()
	stop()
	if len(*commands) != 132 || (*commands)[131] != nimDelete || *destroyed != 1 {
		t.Fatalf("process exit calls=%v destroyed=%d", *commands, *destroyed)
	}
}

func TestTrayHideDoesNotAskToEndTheRun(t *testing.T) {
	commands, _ := stubDesktopTray(t)
	stop := startDesktopTray(0x2a, func() {}, func() {}, nil)
	defer stop()
	show := showHostWindow
	guard := appCloseGuard
	defer func() { showHostWindow, appCloseGuard = show, guard }()
	var shown []uintptr
	showHostWindow = func(_ uintptr, command uintptr) { shown = append(shown, command) }
	appCloseGuard = func(string) bool { t.Error("hiding asked to end a run"); return false }
	(&hostWindow{}).windowProcedure(0x2a, wmCloseWindow, 0, 0)
	if len(shown) != 1 || shown[0] != swHide {
		t.Fatalf("close commands=%v, want SW_HIDE", shown)
	}
	if len(*commands) != 1 || (*commands)[0] != nimAdd {
		t.Fatalf("close changed the persistent tray icon: %v", *commands)
	}
}

func TestTrayIconFailureFallsBackToCloseConfirmation(t *testing.T) {
	stubDesktopTray(t)
	desktopNotifyCall = func(uintptr, *notifyIconData) uintptr { return 0 }
	stop := startDesktopTray(0x2a, func() {}, func() {}, nil)
	defer stop()
	guard := appCloseGuard
	defer func() { appCloseGuard = guard }()
	asked := make(chan string, 1)
	appCloseGuard = func(source string) bool { asked <- source; return false }
	(&hostWindow{}).windowProcedure(0x2a, wmCloseWindow, 0, 0)
	select {
	case source := <-asked:
		if source != "window" {
			t.Fatalf("fallback source = %q", source)
		}
	case <-time.After(time.Second):
		t.Fatal("close did not fall back to the existing confirmation")
	}
}

func TestTrayReturnsAfterTaskbarCreationAndRoutesMenuActions(t *testing.T) {
	commands, _ := stubDesktopTray(t)
	open := 0
	exited := make(chan struct{}, 1)
	stop := startDesktopTray(0x2a, func() { open++ }, func() { exited <- struct{}{} }, nil)
	defer stop()
	if !handleDesktopTrayMessage(0x2a, taskbarCreated, 0, 0) || len(*commands) != 2 || (*commands)[1] != nimAdd {
		t.Fatalf("taskbar creation did not re-add the same icon: %v", *commands)
	}
	previous := selectTrayCommand
	defer func() { selectTrayCommand = previous }()
	selectTrayCommand = func(uintptr) uintptr { return trayOpenCommand }
	handleDesktopTrayMessage(0x2a, wmDesktopNotice, desktopNoticeID, trayRightButtonUp)
	handleDesktopTrayMessage(0x2a, wmDesktopNotice, desktopNoticeID, trayLeftButtonUp)
	if open != 2 {
		t.Fatalf("tray activation count %d, want 2", open)
	}
	selectTrayCommand = func(uintptr) uintptr { return trayExitCommand }
	handleDesktopTrayMessage(0x2a, wmDesktopNotice, desktopNoticeID, trayRightButtonUp)
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("tray Exit was not delivered")
	}
}

func TestTrayNotificationCanBootstrapAPreviouslyHiddenStart(t *testing.T) {
	target, ok := desktopNoticeTarget("http://127.0.0.1:8790/chat#agentb-bootstrap=sample",
		"http://127.0.0.1:8790/chat?session=stand-in", true)
	if !ok || target != "http://127.0.0.1:8790/chat?session=stand-in#agentb-bootstrap=sample" {
		t.Fatalf("tray target=%q ok=%v", target, ok)
	}
	if _, ok := desktopNoticeTarget("http://127.0.0.1:8790/chat", "https://example.test/chat", false); ok {
		t.Fatal("a notification was allowed to navigate outside the app")
	}
}

// (d): a small size survives a relaunch, and a placement that is nonsense or off every
// screen does not come back.
func TestASmallSizeIsRemembered2nm(t *testing.T) {
	root := t.TempDir()
	window := &hostWindow{userDataDir: filepath.Join(root, "webview2")}
	path := window.placementPath()
	if filepath.Dir(path) != root {
		t.Fatalf("the placement is written to %q, which is not the data root", path)
	}

	write := func(placement hostPlacement) {
		data, err := json.Marshal(placement)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(hostPlacement{X: 100, Y: 120, Width: hostMinWidth, Height: hostMinHeight, Physical: true})
	if got := window.readPlacement(); got.Width != hostMinWidth || got.Height != hostMinHeight || got.X != 100 {
		t.Fatalf("the smallest allowed size did not come back: %+v", got)
	}
	// item 34b: a placement from a build before DPI awareness was in 96-DPI
	// units and comes back scaled to this system's DPI.
	write(hostPlacement{X: 100, Y: 120, Width: 800, Height: 600})
	if got := window.readPlacement(); got.Width != systemScale(800) || got.Height != systemScale(600) || !(got.Physical || got.Width >= 800) {
		t.Fatalf("an old placement was not scaled: %+v", got)
	}
	// Smaller than the stated minimum is not a size this window can open at.
	write(hostPlacement{X: 100, Y: 120, Width: 40, Height: 30, Physical: true})
	if got := window.readPlacement(); got.Width != 0 {
		t.Fatalf("a size below the minimum came back: %+v", got)
	}
	// A monitor that is no longer there.
	write(hostPlacement{X: -30000, Y: -30000, Width: 800, Height: 600, Physical: true})
	if got := window.readPlacement(); got.Width != 0 {
		t.Fatalf("a placement off every screen came back: %+v", got)
	}
	// Nothing written at all is not an error, it is the default size.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := window.readPlacement(); got.Width != 0 || got.Height != 0 {
		t.Fatalf("a missing placement invented one: %+v", got)
	}
	// And a window with no data root writes nothing rather than guessing a path.
	if (&hostWindow{}).placementPath() != "" {
		t.Fatal("a window with no data root still names a placement file")
	}
}
