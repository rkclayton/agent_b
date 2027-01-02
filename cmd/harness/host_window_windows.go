//go:build windows

package main

// our own window, so the title bar is ours.
//
// THE FRAME. The window keeps Windows' own left, right and bottom borders and
// loses only the caption: WM_NCCALCSIZE gives the client area the band the
// title bar used to occupy, so the page's 32 px strip becomes the window's top
// edge. Measured before: an --app= window puts 36 px of Edge chrome above a
// 32 px page header, 68 px above content. After: 32 px, and that 32 px is ours.
//
// WHAT WINDOWS STILL OWNS, deliberately. Minimise, maximise, close, snap,
// double-click-to-maximise and the system menu are not reimplemented: the top
// right 84 CSS px (scaled to the window DPI) answer WM_NCHITTEST with
// HTMINBUTTON, HTMAXBUTTON and HTCLOSE, so Windows performs the action and
// Windows 11 shows its snap layouts on the maximise button. The first native
// button-down dispatches the action; the page only paints the glyphs.
//
// NO HOST OBJECT, NO INJECTED SCRIPT, NO CUSTOM SCHEME. The page is the same
// page the server already serves over loopback. Dragging works through
// IsNonClientRegionSupportEnabled, which makes the CSS `app-region: drag` that
// web/css/tokens.css already carries on `.window-titlebar` mean what it says --
// a browser feature, not a channel we opened.

import (
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"harness/internal/hostplatform"
	webserver "harness/internal/web"
)

//go:embed Agent_b.ico
var agentBIcon []byte

const (
	hostStripHeight   = 32 // the page's own strip; W1 measured the native caption at 31 px
	hostButtonWidth   = 28 // compact controls painted by the page in the same top strip
	hostButtonCount   = 3
	hostDefaultWidth  = 1280
	hostDefaultHeight = 860

	// THE ONLY MINIMUM IS THE ONE THE PAGE NEEDS TO STAY USABLE, and
	// these two numbers are measured rather than chosen. wmGetMinMaxInfo was declared
	// here and never handled, so the frame stated nothing and the window kept
	// Windows' own default track size (measured on the operator's machine as
	// 136 x 39) -- a size at which the page is a strip and nothing else.
	//
	// HEIGHT, at 96 DPI and measured in the running page rather than reasoned about:
	// the strip band the transcript starts below (36 px), the composer's own row at
	// its floor (158 px), and three lines of transcript at the 20 px line height the
	// chat log computes to (60 px) -- 254 px of client, plus the 39 px of frame this
	// style carries, is 293. The first arithmetic here said 289 and the layout case
	// measured 57 px of transcript at it, which is two lines and a bit; the number is
	// what the page reported, not what the sum predicted.
	//
	// WIDTH: the three window buttons the strip paints (108 px) beside one chat tab
	// and the new-chat control, measured at 295 px of content in the 304 px client a
	// 320 px window gives. Below that the strip begins to lose tabs rather than
	// overflow them, which the strip is not written for.
	hostMinWidth  = 320
	hostMinHeight = 293

	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmExitSizeMove  = 0x0232
	wmNCCalcSize    = 0x0083
	wmNCHitTest     = 0x0084
	wmNCLButtonDown = 0x00A1
	wmSetIcon       = 0x0080
	wmGetMinMaxInfo = 0x0024
	wmDPIChanged    = 0x02E0
	swShowNormal    = 1
	swHide          = 0
	swShow          = 5
	swMinimize      = 6
	swMaximize      = 3
	swRestore       = 9
	wmHostMinimize  = 0x8001
	wmHostMaximize  = 0x8002
	wmHostClose     = 0x8003
	wmHostActivate  = 0x8004
	wmHostCloseNow  = 0x8005 // item 36r: the close the guard allowed
	wmHostRaise     = 0x8006 // item 36r: front, without un-maximizing
	wmCloseWindow   = 0x0010 // WM_CLOSE: Alt+F4, the taskbar's Close, the system menu

	htClient      = 1
	htCaption     = 2
	htLeft        = 10
	htRight       = 11
	htTop         = 12
	htTopLeft     = 13
	htTopRight    = 14
	htBottom      = 15
	htBottomLeft  = 16
	htBottomRight = 17
	htMinButton   = 8
	htMaxButton   = 9
	htClose       = 20

	wsOverlappedWindow = 0x00CF0000
	cwUseDefault       = ^uintptr(0x7FFFFFFF) // CW_USEDEFAULT

	smCXIcon   = 11
	smCYIcon   = 12
	smCXSmIcon = 49
	smCYSmIcon = 50
)

var (
	procRtlMoveMemory       = syscall.NewLazyDLL("kernel32.dll").NewProc("RtlMoveMemory")
	procDestroyWindow       = user32.NewProc("DestroyWindow")
	procPostQuitMessage     = user32.NewProc("PostQuitMessage")
	procShowWindow          = user32.NewProc("ShowWindow")
	procUpdateWindow        = user32.NewProc("UpdateWindow")
	procGetClientRect       = user32.NewProc("GetClientRect")
	procGetWindowRect       = user32.NewProc("GetWindowRect")
	procIsZoomed            = user32.NewProc("IsZoomed")
	procGetSystemMetric     = user32.NewProc("GetSystemMetrics")
	procLoadCursor          = user32.NewProc("LoadCursorW")
	procSetWindowText       = user32.NewProc("SetWindowTextW")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procSwitchToThisWindow  = user32.NewProc("SwitchToThisWindow")
	procPostMessage         = user32.NewProc("PostMessageW")
	procSendMessage         = user32.NewProc("SendMessageW")
	procCreateIconResource  = user32.NewProc("CreateIconFromResourceEx")
	procIsIconic            = user32.NewProc("IsIconic")
	procGetDpiForWindow     = user32.NewProc("GetDpiForWindow")
	procSetWindowPosDPI     = user32.NewProc("SetWindowPos")
	procMonitorFromRect     = user32.NewProc("MonitorFromRect")
	procSetAppUserModelID   = syscall.NewLazyDLL("shell32.dll").NewProc("SetCurrentProcessExplicitAppUserModelID")
	showHostWindow          = func(hwnd, command uintptr) { procShowWindow.Call(hwnd, command) }
)

const agentBAppUserModelID = "Agent_b.Agent_b"

func iconForSize(width, height int32) syscall.Handle {
	if len(agentBIcon) < 6 || binary.LittleEndian.Uint16(agentBIcon[:2]) != 0 || binary.LittleEndian.Uint16(agentBIcon[2:4]) != 1 {
		return 0
	}
	count := int(binary.LittleEndian.Uint16(agentBIcon[4:6]))
	bestOffset, bestSize, bestScore := 0, 0, int(^uint(0)>>1)
	for index := 0; index < count; index++ {
		entry := 6 + index*16
		if entry+16 > len(agentBIcon) {
			break
		}
		w, h := int(agentBIcon[entry]), int(agentBIcon[entry+1])
		if w == 0 {
			w = 256
		}
		if h == 0 {
			h = 256
		}
		size := int(binary.LittleEndian.Uint32(agentBIcon[entry+8 : entry+12]))
		offset := int(binary.LittleEndian.Uint32(agentBIcon[entry+12 : entry+16]))
		if size < 1 || offset < 0 || offset+size > len(agentBIcon) {
			continue
		}
		score := absInt(w-int(width)) + absInt(h-int(height))
		if score < bestScore {
			bestOffset, bestSize, bestScore = offset, size, score
		}
	}
	if bestSize == 0 {
		return 0
	}
	handle, _, _ := procCreateIconResource.Call(uintptr(unsafe.Pointer(&agentBIcon[bestOffset])), uintptr(bestSize), 1, 0x00030000, uintptr(width), uintptr(height), 0)
	return syscall.Handle(handle)
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

var hostWindowState struct {
	sync.RWMutex
	hwnd uintptr
}

func requestHostWindowAction(action, title string) bool {
	hostWindowState.RLock()
	hwnd := hostWindowState.hwnd
	hostWindowState.RUnlock()
	if hwnd == 0 {
		return false
	}
	if action == "title" {
		value, err := syscall.UTF16PtrFromString(title)
		if err != nil {
			return false
		}
		ok, _, _ := procSetWindowText.Call(hwnd, uintptr(unsafe.Pointer(value)))
		return ok != 0
	}
	message := map[string]uintptr{"minimize": wmHostMinimize, "maximize": wmHostMaximize, "close": wmHostClose, "close-now": wmHostCloseNow}[action]
	if message == 0 {
		return false
	}
	ok, _, _ := procPostMessage.Call(hwnd, message, hostPressPage, 0)
	return ok != 0
}

type rect struct{ left, top, right, bottom int32 }

type point struct{ x, y int32 }

// hostWindow is the whole of our side of the window. One per process: the
// product is one process and one binary, and the window is a mode of it.
type hostWindow struct {
	watch       pageWatch
	hwnd        uintptr
	controller  unsafe.Pointer
	webview     unsafe.Pointer
	browserTree *hostplatform.ManagedCommandTree

	environmentHandler      *comHandler
	controllerHandler       *comHandler
	printRequest, printDone *comHandler
	printing                string
	printer                 framePrinter
	newWindowRequested      *comHandler
	newWindowToken          int64

	url                              string
	userDataDir                      string
	ready                            chan error
	opened                           bool
	visibilitySet, controllerVisible bool
	motionHidden                     bool
	classAtom                        uintptr
	windowProc                       uintptr
}

// comHandler is a COM object implemented in Go: a pointer to a vtable, followed
// by nothing the caller may touch. The vtable and the object are kept alive by
// the hostWindow that owns them, so neither is collected while WebView2 holds a
// reference.
type comHandler struct {
	vtable *[4]uintptr
	// keepalive holds the syscall trampolines so they outlive the call.
	keepalive []uintptr
}

func newCOMHandler(invoke func(errorCode uintptr, result unsafe.Pointer) uintptr) *comHandler {
	handler := &comHandler{vtable: new([4]uintptr)}
	queryInterface := syscall.NewCallback(func(this uintptr, iid unsafe.Pointer, object *uintptr) uintptr {
		// The only interfaces we claim are IUnknown and the one handler
		// interface this object was made for; WebView2 asks for nothing else.
		if object != nil {
			*object = this
		}
		return 0
	})
	addRef := syscall.NewCallback(func(this uintptr) uintptr { return 1 })
	release := syscall.NewCallback(func(this uintptr) uintptr { return 1 })
	invokeCallback := syscall.NewCallback(func(this, errorCode uintptr, result unsafe.Pointer) uintptr {
		return invoke(errorCode, result)
	})
	handler.vtable[0] = queryInterface
	handler.vtable[1] = addRef
	handler.vtable[2] = release
	handler.vtable[3] = invokeCallback
	handler.keepalive = []uintptr{queryInterface, addRef, release, invokeCallback}
	return handler
}

// pointer is the address the COM caller sees: a pointer to a pointer to the
// vtable, which is exactly what a COM interface pointer is.
func (h *comHandler) pointer() uintptr { return uintptr(unsafe.Pointer(&h.vtable)) }

// comCall invokes method `index` on a COM interface pointer. An interface
// pointer points at the vtable pointer, so the method is two dereferences away.
// A COM interface pointer is kept as unsafe.Pointer rather than uintptr all the
// way through: the vtable walk is then pointer-to-pointer arithmetic that go vet
// accepts, instead of a uintptr round trip it rightly distrusts.
func comCall(iface unsafe.Pointer, index int, args ...uintptr) uintptr {
	if iface == nil {
		return 0x80004003 // E_POINTER
	}
	vtable := *(**[64]uintptr)(iface)
	method := vtable[index]
	result, _, _ := syscall.SyscallN(method, append([]uintptr{uintptr(iface)}, args...)...)
	return result
}

func comRelease(iface unsafe.Pointer) {
	if iface != nil {
		comCall(iface, 2)
	}
}

func systemMetric(index int) int32 {
	value, _, _ := procGetSystemMetric.Call(uintptr(index))
	return int32(value)
}

// hostFrameDebug is on only with AGENTB_HOST_FRAME_DEBUG, so the smoke can see
// which frame messages arrive without the product logging them in service.
func hostFrameDebug(format string, args ...any) {
	if os.Getenv("AGENTB_HOST_FRAME_DEBUG") == "" {
		return
	}
	log.Printf("host frame: "+format, args...)
}

func isMaximized(hwnd uintptr) bool {
	zoomed, _, _ := procIsZoomed.Call(hwnd)
	return zoomed != 0
}

func isMinimized(hwnd uintptr) bool {
	iconic, _, _ := procIsIconic.Call(hwnd)
	return iconic != 0
}

func isHostVisible(hwnd uintptr) bool {
	visible, _, _ := procIsWindowVisible.Call(hwnd)
	return visible != 0
}

// windowProcedure is the whole of the frame. Everything it does is either
// "give the client area the caption's band" or "tell Windows which part of the
// frame this point is", and Windows does the rest.
// lParam is an integer message parameter. Only messages whose contract says it
// names a Windows-owned structure convert it to a pointer, at the point of use.
func (w *hostWindow) windowProcedure(hwnd, message, wParam, lParam uintptr) uintptr {
	switch message {
	case 0x0113: // WM_TIMER
		if wParam == hostWatchTimer {
			w.syncMotion()
			w.probePage()
			return 0
		}
	case wmClosePrinter:
		w.printer.close()
		return 0
	case wmRecoverRenderer:
		if w.watch.rendererExited {
			w.reloadPage("renderer")
		}
		return 0
	case wmNCCalcSize:
		// BOTH forms matter. With wParam TRUE lParam is an NCCALCSIZE_PARAMS,
		// with wParam FALSE it is a bare RECT -- and since NCCALCSIZE_PARAMS
		// begins with rgrc[0], the same pointer serves for both. The first
		// draft handled only the TRUE form and let the FALSE one fall through
		// to DefWindowProc, which put the caption straight back: the frame
		// measured 31 px of chrome above the page, exactly the title bar the
		// window was supposed to have lost.
		//
		// Preserve Windows' left, right and bottom non-client bands so every
		// edge and corner keeps the normal OS resize cursor and behavior. Only
		// the caption band is reclaimed: the page's 32 px strip is the top edge.
		hostFrameDebug("NCCALCSIZE wParam=%d", wParam)
		var params rect
		procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&params)), lParam, unsafe.Sizeof(params))
		borderX := systemMetric(32) + systemMetric(92) // SM_CXFRAME + SM_CXPADDEDBORDER
		borderY := systemMetric(33) + systemMetric(92)
		// A MAXIMISED window is the exception: without insetting by the frame
		// it spills over the screen edge and the taskbar, which is the classic
		// borderless-window bug.
		if isMaximized(hwnd) {
			params.left += borderX
			params.right -= borderX
			params.top += borderY
			params.bottom -= borderY
		} else {
			params.left += borderX
			params.right -= borderX
			params.bottom -= borderY
		}
		procRtlMoveMemory.Call(lParam, uintptr(unsafe.Pointer(&params)), unsafe.Sizeof(params))
		return 0

	case wmNCHitTest:
		// Windows keeps every caption behaviour; it is only told where things
		// are. The page paints the button glyphs and never sees these clicks.
		var window rect
		procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&window)))
		position := lParam
		x := int32(int16(position & 0xFFFF))
		y := int32(int16((position >> 16) & 0xFFFF))
		relativeX, relativeY := x-window.left, y-window.top
		width := window.right - window.left
		borderX := systemMetric(32) + systemMetric(92)
		borderY := systemMetric(33) + systemMetric(92)
		return hostHitTest(relativeX, relativeY, width, window.bottom-window.top, borderX, borderY, isMaximized(hwnd), hostDPI(hwnd))
	case wmNCLButtonDown:
		if action := hostCaptionMessage(wParam); action != 0 {
			procPostMessage.Call(hwnd, action, wParam, 0)
			return 0
		}

	case 0x0018: // WM_SHOWWINDOW
		w.setMotionHidden(wParam == 0 || isMinimized(hwnd))
	case wmSize:
		w.resizeController()
		w.syncMotion()
		w.syncControllerVisibility()
		return 0

	case wmDPIChanged:
		// item 34b: moved to a monitor with another scale, the window takes the
		// size Windows suggests for it there; the page follows on WM_SIZE.
		var suggested rect
		procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&suggested)), lParam, unsafe.Sizeof(suggested))
		const swpNoZOrder, swpNoActivate = 0x0004, 0x0010
		procSetWindowPosDPI.Call(hwnd, 0, uintptr(suggested.left), uintptr(suggested.top),
			uintptr(suggested.right-suggested.left), uintptr(suggested.bottom-suggested.top), swpNoZOrder|swpNoActivate)
		w.resizeController()
		return 0

	case wmGetMinMaxInfo:
		// Answering it is
		// what lets the bottom and right edges drag all the way to the stated
		// minimum and no further, and it is the only clamp this window has.
		var info minMaxInfo
		procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&info)), lParam, unsafe.Sizeof(info))
		info.minTrackSize.x, info.minTrackSize.y = hostMinimumTrack(hwnd)
		procRtlMoveMemory.Call(lParam, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
		return 0

	case wmExitSizeMove:
		// the size he chose is his. Written when the drag ends rather than on
		// every WM_SIZE, which would be a file write per frame of a resize.
		w.savePlacement()
		return 0

	case wmHostMinimize:
		if !recordHostPress(hwnd, "minimize", wParam) {
			return 0
		}
		procShowWindow.Call(hwnd, swMinimize)
		return 0
	case wmHostMaximize:
		if !recordHostPress(hwnd, "maximize", wParam) {
			return 0
		}
		if isMaximized(hwnd) {
			procShowWindow.Call(hwnd, swRestore)
		} else {
			procShowWindow.Call(hwnd, swMaximize)
		}
		return 0
	case wmHostClose:
		if !recordHostPress(hwnd, "close", wParam) {
			return 0
		}
		w.closeWindow(hwnd)
		return 0
	case wmCloseWindow:
		w.closeWindow(hwnd)
		return 0
	case wmHostCloseNow:
		procDestroyWindow.Call(hwnd)
		return 0
	case wmHostRaise:
		w.showWindow(hwnd)
		return 0
	case wmHostActivate:
		w.showWindow(hwnd)
		procSwitchToThisWindow.Call(hwnd, 1)
		return 0

	case wmDestroy:
		if w.opened {
			w.savePlacement()
		}
		procPostQuitMessage.Call(0)
		return 0
	}
	result, _, _ := procDefWindowProc.Call(hwnd, message, wParam, lParam)
	return result
}

func (w *hostWindow) closeWindow(hwnd uintptr) {
	remind, canHide := trayHideReminder()
	if !canHide {
		guardHostClose(hwnd, "window")
		return
	}
	w.savePlacement()
	showHostWindow(hwnd, swHide)
	w.syncControllerVisibility()
	if remind != nil {
		go remind()
	}
}

func (w *hostWindow) showWindow(hwnd uintptr) {
	if isMinimized(hwnd) {
		showHostWindow(hwnd, swRestore)
	} else if !isHostVisible(hwnd) {
		showHostWindow(hwnd, swShow)
	}
	w.syncControllerVisibility()
	if w.webview != nil {
		if target, ok := desktopNoticeTarget(w.url, takeDesktopNoticeLink(), false); ok {
			desktopNavigate(w, target)
		}
	}
	desktopActivate(hwnd)
}

func desktopNoticeTarget(initial, link string, bootstrap bool) (string, bool) {
	if link == "" {
		return "", false
	}
	origin, originErr := url.Parse(initial)
	target, targetErr := url.Parse(link)
	if originErr != nil || targetErr != nil || target.Scheme != origin.Scheme || target.Host != origin.Host || target.User != nil {
		return "", false
	}
	if bootstrap {
		target.Fragment = origin.Fragment
	}
	return target.String(), true
}

func hostCaptionMessage(hit uintptr) uintptr {
	return map[uintptr]uintptr{htMinButton: wmHostMinimize, htMaxButton: wmHostMaximize, htClose: wmHostClose}[hit]
}

func hostHitTest(x, y, width, height, borderX, borderY int32, maximized bool, dpi int32) uintptr {
	contentTop := int32(0)
	if maximized {
		contentTop = borderY
	}
	contentRight := width - borderX
	stripHeight := scaleHostPixel(hostStripHeight, dpi)
	buttonWidth := scaleHostPixel(hostButtonWidth, dpi)
	buttons := buttonWidth * hostButtonCount
	if y >= contentTop && y < contentTop+stripHeight && x >= contentRight-buttons && x < contentRight {
		switch (x - (contentRight - buttons)) / buttonWidth {
		case 0:
			return htMinButton
		case 1:
			return htMaxButton
		default:
			return htClose
		}
	}
	if !maximized {
		atTop, atBottom := y < borderY, y >= height-borderY
		atLeft, atRight := x < borderX, x >= width-borderX
		switch {
		case atTop && atLeft:
			return htTopLeft
		case atTop && atRight:
			return htTopRight
		case atBottom && atLeft:
			return htBottomLeft
		case atBottom && atRight:
			return htBottomRight
		case atTop:
			return htTop
		case atBottom:
			return htBottom
		case atLeft:
			return htLeft
		case atRight:
			return htRight
		}
	}

	return htClient
}

const hostPressPage = 1

var hostPresses struct {
	sync.Mutex
	action string
	route  string
	at     time.Time
}

func hostDPI(hwnd uintptr) int32 {
	if procGetDpiForWindow.Find() == nil {
		if value, _, _ := procGetDpiForWindow.Call(hwnd); value >= 48 {
			return int32(value)
		}
	}
	return 96
}

func scaleHostPixel(value, dpi int32) int32 { return value * dpi / 96 }

// guardHostClose asks, off the UI thread, whether the app may close now (item 36r). With a run
// in session the window stays, comes back from the taskbar if minimized, and the page asks.
func guardHostClose(hwnd uintptr, source string) {
	go func() {
		if appCloseGuard == nil || appCloseGuard(source) {
			procPostMessage.Call(hwnd, wmHostCloseNow, 0, 0)
			return
		}
		procPostMessage.Call(hwnd, wmHostRaise, 0, 0)
	}()
}

func recordHostPress(hwnd uintptr, action string, source uintptr) bool {
	route, hit := "caption", source
	if source == hostPressPage {
		route, hit = "page", htClient
	}
	now := time.Now()
	hostPresses.Lock()
	defer hostPresses.Unlock()
	if hostPresses.action == action && hostPresses.route != route && now.Sub(hostPresses.at) < 75*time.Millisecond {
		return false
	}
	hostPresses.action, hostPresses.route, hostPresses.at = action, route, now
	dpi := hostDPI(hwnd)
	log.Printf("host window press: button=%s route=%s hit=%d scale=%d action=%s", action, route, hit, dpi*100/96, action)
	return true
}

// minMaxInfo is what WM_GETMINMAXINFO hands us to fill in. Only minTrackSize is
// written; every other field stays as Windows computed it.
type minMaxInfo struct {
	reserved     point
	maxSize      point
	maxPosition  point
	minTrackSize point
	maxTrackSize point
}

// hostMinimumTrack is hostMinWidth x hostMinHeight in the window's own DPI, so the
// stated minimum means the same thing on a 150% display as on a 100% one.
func hostMinimumTrack(hwnd uintptr) (int32, int32) {
	dpi := hostDPI(hwnd)
	return hostMinWidth * dpi / 96, hostMinHeight * dpi / 96
}

// placementPath is beside the marker file the launcher writes, in the data root:
// the WebView2 folder is WebView2's, and this is ours.
func (w *hostWindow) placementPath() string {
	if strings.TrimSpace(w.userDataDir) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(w.userDataDir), "window-placement.json")
}

type hostPlacement struct {
	X      int32 `json:"x"`
	Y      int32 `json:"y"`
	Width  int32 `json:"width"`
	Height int32 `json:"height"`
	// Physical marks a placement written by a DPI-aware build (item 34b), in
	// physical pixels; older ones were in 96-DPI units and are scaled on read.
	Physical bool `json:"physical,omitempty"`
}

var procGetDpiForSystem = user32.NewProc("GetDpiForSystem")

// systemScale is the system DPI over 96, 1 where it cannot be read.
func systemScale(value int32) int32 {
	if procGetDpiForSystem.Find() != nil {
		return value
	}
	dpi, _, _ := procGetDpiForSystem.Call()
	if dpi < 96 {
		return value
	}
	return int32(int64(value) * int64(dpi) / 96)
}

// savePlacement records where the window is, so the next launch opens it there.
// Nothing is recorded while it is minimised or maximised: those are states, not
// sizes, and writing them would lose the size underneath.
func (w *hostWindow) savePlacement() {
	path := w.placementPath()
	if path == "" || w.hwnd == 0 || isMaximized(w.hwnd) || isMinimized(w.hwnd) {
		return
	}
	var window rect
	if ok, _, _ := procGetWindowRect.Call(w.hwnd, uintptr(unsafe.Pointer(&window))); ok == 0 {
		return
	}
	placement := hostPlacement{X: window.left, Y: window.top, Width: window.right - window.left, Height: window.bottom - window.top, Physical: true}
	if placement.Width <= 0 || placement.Height <= 0 {
		return
	}
	data, err := json.Marshal(placement)
	if err != nil {
		return
	}
	// A placement that cannot be written is not worth failing a launch over.
	_ = os.WriteFile(path, data, 0o600)
}

// readPlacement returns the remembered placement, or zero values when there is
// none, when it cannot be read, or when it would open the window off every screen
// this machine currently has -- a laptop that was docked yesterday must not open
// its window onto a monitor that is no longer there.
func (w *hostWindow) readPlacement() hostPlacement {
	path := w.placementPath()
	if path == "" {
		return hostPlacement{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return hostPlacement{}
	}
	var placement hostPlacement
	if err := json.Unmarshal(data, &placement); err != nil {
		return hostPlacement{}
	}
	if !placement.Physical {
		placement.X, placement.Y = systemScale(placement.X), systemScale(placement.Y)
		placement.Width, placement.Height = systemScale(placement.Width), systemScale(placement.Height)
	}
	if placement.Width < hostMinWidth || placement.Height < hostMinHeight {
		return hostPlacement{}
	}
	corner := rect{left: placement.X, top: placement.Y, right: placement.X + placement.Width, bottom: placement.Y + placement.Height}
	if monitor, _, _ := procMonitorFromRect.Call(uintptr(unsafe.Pointer(&corner)), 0); monitor == 0 {
		return hostPlacement{}
	}
	return placement
}

func (w *hostWindow) resizeController() {
	if w.controller == nil {
		return
	}
	var client rect
	procGetClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&client)))
	comCall(w.controller, 6, uintptr(unsafe.Pointer(&client))) // put_Bounds
}

func (w *hostWindow) syncControllerVisibility() {
	if w.controller == nil {
		return
	}
	visible := isHostVisible(w.hwnd) && !isMinimized(w.hwnd)
	if w.visibilitySet && visible == w.controllerVisible {
		return
	}
	var value uintptr
	if visible {
		value = 1
	}
	if comCall(w.controller, 4, value) == 0 { // put_IsVisible
		w.visibilitySet, w.controllerVisible = true, visible
	}
}

// runHostWindow opens the window and does not return until it closes. It runs
// on the calling goroutine's OS thread: a window and its message pump belong to
// one thread, and WebView2's completion handlers arrive on that pump.
//
// Any failure before the page is showing returns an error, and the caller falls
// back to the browser window with the reason logged. The product never loses
// its way in: the host is an improvement on the window, not a new dependency
// for running at all.
func runHostWindow(url, userDataDir, title, applicationRoot string) (err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// DestroyWindow posts WM_QUIT even on a failed controller callback.
	// DispatchMessage can deliver that error before GetMessage takes the quit.
	// Drain after disposal, still on this attempt's thread.
	defer discardThreadQuitMessages()

	if detail := strings.TrimSpace(os.Getenv("AGENTB_TEST_HOST_WINDOW_FAILURE")); detail != "" {
		return fmt.Errorf("test host-window failure: %s", detail)
	}
	if _, probeErr := hostWindowAvailable(); probeErr != nil {
		return probeErr
	}

	// Apartment-threaded: WebView2 requires an STA on the UI thread.
	procCoInitializeEx.Call(0, 2)
	defer procCoUninitialize.Call()

	window := &hostWindow{url: url, userDataDir: userDataDir, ready: make(chan error, 1)}
	defer window.dispose()

	if err := window.create(title); err != nil {
		return err
	}
	hostWindowState.Lock()
	hostWindowState.hwnd = window.hwnd
	webserver.SetFolderPickerOwner(window.hwnd)
	hostWindowState.Unlock()
	defer func() {
		hostWindowState.Lock()
		if hostWindowState.hwnd == window.hwnd {
			hostWindowState.hwnd = 0
			webserver.SetFolderPickerOwner(0)
		}
		hostWindowState.Unlock()
	}()
	if err := window.startWebView(); err != nil {
		return err
	}
	return window.pump()
}

func (window *hostWindow) pump() error {
	var message windowMessage
	for {
		result, _, callErr := procGetMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(result) < 0 {
			return fmt.Errorf("host window message pump: %w", callErr)
		}
		if result == 0 {
			select {
			case readyErr := <-window.ready:
				if readyErr != nil {
					return readyErr
				}
			default:
			}
			if !window.opened {
				return errWindowNotReady
			}
			return nil
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&message)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&message)))
		select {
		case readyErr := <-window.ready:
			if readyErr != nil {
				return readyErr
			}
			recordWindowFate("host window: opened")
		default:
		}
	}
}

// watchActivation owns the activation event for the life of the server, not
// of one window: a server started without a window must still
// answer a later launch. Only this user and SYSTEM may signal it.
func watchActivation(applicationRoot string, activated func()) {
	attributes, release := userOnlyAttributes()
	if attributes == nil {
		return
	}
	defer release()
	name, _ := syscall.UTF16PtrFromString(activateEventName(applicationRoot, os.Getpid()))
	event, _, createErr := procCreateEvent.Call(uintptr(unsafe.Pointer(attributes)), 0, 0, uintptr(unsafe.Pointer(name)))
	if event == 0 || createErr == syscall.ERROR_ALREADY_EXISTS {
		if event != 0 {
			syscall.CloseHandle(syscall.Handle(event))
		}
		return
	}
	go func() {
		defer syscall.CloseHandle(syscall.Handle(event))
		for {
			if wait, _ := syscall.WaitForSingleObject(syscall.Handle(event), syscall.INFINITE); wait != syscall.WAIT_OBJECT_0 {
				return
			}
			activated()
		}
	}()
}

// raiseHostWindow brings an existing window to the front; false when there is
// no window to raise.
func raiseHostWindow() bool {
	hostWindowState.RLock()
	hwnd := hostWindowState.hwnd
	hostWindowState.RUnlock()
	if hwnd == 0 {
		return false
	}
	ok, _, _ := procPostMessage.Call(hwnd, wmHostActivate, 0, 0)
	if ok != 0 {
		recordWindowFate("host window: brought to the front for a later launch")
	}
	return ok != 0
}

var (
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procUnregisterClass  = user32.NewProc("UnregisterClassW")
)

func (w *hostWindow) create(title string) error {
	return w.createWindow(title, true)
}

func (w *hostWindow) createWindow(title string, show bool) error {
	appID, _ := syscall.UTF16PtrFromString(agentBAppUserModelID)
	if result, _, _ := procSetAppUserModelID.Call(uintptr(unsafe.Pointer(appID))); int32(result) < 0 {
		return fmt.Errorf("setting the Agent_b AppUserModelID failed (0x%X)", uint32(result))
	}
	className, err := syscall.UTF16PtrFromString("Agent_b-host-window")
	if err != nil {
		return err
	}
	windowTitle, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return err
	}
	instance, _, _ := procGetModuleHandle.Call(0)
	cursor, _, _ := procLoadCursor.Call(0, 32512) // IDC_ARROW
	icon := iconForSize(systemMetric(smCXIcon), systemMetric(smCYIcon))
	iconSmall := iconForSize(systemMetric(smCXSmIcon), systemMetric(smCYSmIcon))
	if icon == 0 || iconSmall == 0 {
		return fmt.Errorf("loading the embedded Agent_b icon failed")
	}
	w.windowProc = syscall.NewCallback(func(hwnd, message, wParam, lParam uintptr) uintptr {
		// THE ONE BOUNDARY WINDOWS CALLS INTO GO, and until now it
		// had no recover() at all. A panic here takes the whole process with it —
		// server and window together — which is what the operator saw when he
		// dragged the window mid-stream: the journal stops on a model.delta and
		// nothing anywhere names a cause. This does not swallow the fault; it
		// writes the record and re-panics, because a window procedure that
		// pretends to have handled a message leaves a process lying about itself.
		defer recoverCrash("host window procedure", crashLauncherLine)
		return w.windowProcedure(hwnd, message, wParam, lParam)
	})
	// Windows owns the class brush after successful registration. COLORREF is BGR.
	gdi := syscall.NewLazyDLL("gdi32.dll")
	brush, _, err := gdi.NewProc("CreateSolidBrush").Call(0x14100d)
	if brush == 0 {
		return fmt.Errorf("create host background brush: %w", err)
	}
	class := wndClassEx{background: syscall.Handle(brush), wndProc: w.windowProc, instance: syscall.Handle(instance), className: className, cursor: syscall.Handle(cursor), icon: icon, iconSm: iconSmall}
	class.size = uint32(unsafe.Sizeof(class))
	atom, _, _ := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&class)))
	if atom == 0 {
		gdi.NewProc("DeleteObject").Call(brush)
		return fmt.Errorf("registering the host window class failed")
	}
	w.classAtom = atom
	// the window opens where it was left, at the size it was left,
	// including a small one. Nothing remembered it before this: every launch was
	// 1280 x 860 whatever the operator had dragged it to.
	x, y := uintptr(cwUseDefault), uintptr(cwUseDefault)
	width, height := uintptr(systemScale(hostDefaultWidth)), uintptr(systemScale(hostDefaultHeight))
	if placement := w.readPlacement(); placement.Width > 0 {
		x, y = uintptr(placement.X), uintptr(placement.Y)
		width, height = uintptr(placement.Width), uintptr(placement.Height)
	}
	hwnd, _, _ := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(windowTitle)),
		wsOverlappedWindow, x, y, width, height, 0, 0, instance, 0)
	if hwnd == 0 {
		return fmt.Errorf("creating the host window failed")
	}
	w.hwnd = hwnd
	procSendMessage.Call(hwnd, wmSetIcon, 1, uintptr(icon))
	procSendMessage.Call(hwnd, wmSetIcon, 0, uintptr(iconSmall))
	if !show {
		return nil
	}
	// A detached installed launch uses STARTF_USESHOWWINDOW/SW_HIDE to keep its
	// console out of sight. Windows applies that startup value to the first
	// ShowWindow call regardless of our argument; the second call is the native
	// host's own visibility decision.
	procShowWindow.Call(hwnd, swShowNormal)
	procShowWindow.Call(hwnd, swShowNormal)
	procUpdateWindow.Call(hwnd)
	return nil
}

func controllerError(step string, code uint32) error {
	if code == 0x800700AA {
		return fmt.Errorf("%s failed (0x%X): %w", step, code, errWindowBusy)
	}
	return fmt.Errorf("%s failed (0x%X)", step, code)
}

// The completion is delivered on the host window's STA message pump.
var createHostController = func(environment unsafe.Pointer, hwnd uintptr, handler *comHandler) uintptr {
	return comCall(environment, 3, hwnd, handler.pointer())
}

// startWebView runs the two-step asynchronous creation WebView2 requires: an
// environment, then a controller parented to our window. Both completions
// arrive on this thread's message pump, which is why the caller must pump.
func (w *hostWindow) startWebView() error {
	userDataFolder, err := syscall.UTF16PtrFromString(w.userDataDir)
	if err != nil {
		return err
	}
	w.environmentHandler = newCOMHandler(func(errorCode uintptr, environment unsafe.Pointer) uintptr {
		if errorCode != 0 || environment == nil {
			w.finish(fmt.Errorf("creating the WebView2 environment failed (0x%X)", uint32(errorCode)))
			return 0
		}
		comCall(environment, 1)
		w.printer.environment = environment
		w.controllerHandler = newCOMHandler(func(errorCode uintptr, controller unsafe.Pointer) uintptr {
			if errorCode != 0 || controller == nil {
				w.finish(controllerError("creating the WebView2 controller", uint32(errorCode)))
				return 0
			}
			comCall(controller, 1) // AddRef: the handler's reference is ours to keep
			w.controller = controller
			w.finish(w.attach())
			return 0
		})
		// ICoreWebView2Environment::CreateCoreWebView2Controller is index 3.
		if result := createHostController(environment, w.hwnd, w.controllerHandler); result != 0 {
			w.finish(controllerError("CreateCoreWebView2Controller", uint32(result)))
		}
		return 0
	})
	// Set the initial surface before controller creation as well as the
	// controller property below, so even the first unpainted frame is dark.
	const key = "WEBVIEW2_DEFAULT_BACKGROUND_COLOR"
	old, exists := os.LookupEnv(key)
	if err := os.Setenv(key, "FF0D1014"); err != nil {
		log.Printf("WebView2 initial background: %v", err)
	}
	defer func() {
		var err error
		if exists {
			err = os.Setenv(key, old)
		} else {
			err = os.Unsetenv(key)
		}
		if err != nil {
			log.Printf("WebView2 background restore: %v", err)
		}
	}()
	defer hostDebugArguments()()
	result, _, _ := procCreateEnvironment.Call(0, uintptr(unsafe.Pointer(userDataFolder)), 0, w.environmentHandler.pointer())
	if result != 0 {
		return fmt.Errorf("CreateCoreWebView2EnvironmentWithOptions failed (0x%X)", uint32(result))
	}
	return nil
}

// attach settles the controller: the page fills the client area, the CSS
// app-region regions become draggable, and the one URL we ever load is the
// loopback page the server is already serving.
func (w *hostWindow) attach() error {
	var webview unsafe.Pointer
	if result := comCall(w.controller, 25, uintptr(unsafe.Pointer(&webview))); result != 0 || webview == nil {
		return fmt.Errorf("get_CoreWebView2 failed (0x%X)", uint32(result))
	}
	w.webview = webview
	// ICoreWebView2Controller2::put_DefaultBackgroundColor takes four
	// bytes by value, in memory order A, R, G, B.
	var controller2 unsafe.Pointer
	backgroundIID := guid{0xC979903E, 0xD4CA, 0x4228, [8]byte{0x92, 0xEB, 0x47, 0xEE, 0x3F, 0xA9, 0x6E, 0xAB}}
	if hr := comCall(w.controller, 0, uintptr(unsafe.Pointer(&backgroundIID)), uintptr(unsafe.Pointer(&controller2))); hr == 0 && controller2 != nil {
		if code := comCall(controller2, 27, 0x14100dff); code != 0 {
			log.Printf("WebView2 background failed (0x%X)", uint32(code))
		}
		comRelease(controller2)
	} else {
		log.Printf("WebView2 Controller2 unavailable (0x%X)", uint32(hr))
	}
	var browser uint32
	if comCall(webview, 37, uintptr(unsafe.Pointer(&browser))) == 0 { // get_BrowserProcessId
		webserver.SetWindowBrowserProcess(browser)
		tree, err := hostplatform.OwnWebViewProcess(browser)
		w.browserTree = tree
		if err != nil {
			log.Printf("WebView2 process ownership: %v", err)
		}
	}
	w.installAnswerPrinter()
	if err := w.installBrowserOpener(); err != nil {
		return err
	}

	// Non-client region support is what makes `app-region: drag` in
	// web/css/tokens.css mean something. It is a browser setting, not a channel
	// to the page: no host object, no injected script, no custom scheme.
	var settings unsafe.Pointer
	if result := comCall(webview, 3, uintptr(unsafe.Pointer(&settings))); result == 0 && settings != nil {
		defer comRelease(settings)
		var settings9 unsafe.Pointer
		iid := guid{0x0528a73b, 0xe92d, 0x49f4, [8]byte{0x92, 0x7a, 0xe5, 0x47, 0xdd, 0xda, 0xa3, 0x7d}}
		if result := comCall(settings, 0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&settings9))); result == 0 && settings9 != nil {
			defer comRelease(settings9)
			comCall(settings9, 38, 1) // put_IsNonClientRegionSupportEnabled(TRUE)
		}
	}

	w.resizeController()
	w.syncControllerVisibility()

	destination := w.url
	if notice, ok := desktopNoticeTarget(w.url, takeDesktopNoticeLink(), true); ok {
		destination = notice
	}
	target, err := syscall.UTF16PtrFromString(destination)
	if err != nil {
		return err
	}
	if result := comCall(webview, 5, uintptr(unsafe.Pointer(target))); result != 0 { // Navigate
		return fmt.Errorf("Navigate failed (0x%X)", uint32(result))
	}
	w.startWatch()
	return nil
}

type guid struct {
	data1 uint32
	data2 uint16
	data3 uint16
	data4 [8]byte
}

func (w *hostWindow) finish(err error) {
	w.opened = err == nil
	select {
	case w.ready <- err:
	default:
	}
	if err != nil && w.hwnd != 0 {
		procDestroyWindow.Call(w.hwnd)
	}
}

func (w *hostWindow) dispose() {
	w.stopWatch()
	w.printer.close()
	if w.printer.environment != nil {
		comRelease(w.printer.environment)
		w.printer.environment = nil
	}
	webserver.SetWindowBrowserProcess(0)
	if w.newWindowRequested != nil {
		comCall(w.webview, 45, uintptr(w.newWindowToken)) // remove_NewWindowRequested
		w.newWindowRequested = nil
	}
	if w.controller != nil {
		comCall(w.controller, 24) // Close
		comRelease(w.controller)
		w.controller = nil
	}
	if w.webview != nil {
		comRelease(w.webview)
		w.webview = nil
	}
	if w.browserTree != nil {
		w.browserTree.Stop()
		w.browserTree = nil
	}
	if w.hwnd != 0 {
		procDestroyWindow.Call(w.hwnd)
		w.hwnd = 0
	}
	// A retried window registers its class again, bound to its own procedure.
	if w.classAtom != 0 {
		instance, _, _ := procGetModuleHandle.Call(0)
		procUnregisterClass.Call(w.classAtom, instance)
		w.classAtom = 0
	}
}

// The top document can request only this fixed operation, never supply a protocol
// command, script or path. The picker and writable handle stay in the page.
func (w *hostWindow) installAnswerPrinter() {
	origin, err := url.Parse(w.url)
	if err != nil || origin.Host == "" {
		return
	}
	read := webViewString
	failure, _ := syscall.UTF16PtrFromString("{\"printFailed\":true}")
	finish := func(code uintptr, result unsafe.Pointer) uintptr {
		if w.printer.controller != nil {
			procPostMessage.Call(w.hwnd, wmClosePrinter, 0, 0)
		}
		target := w.printing
		w.printing = ""
		if target == "" || read(w.webview, 4) != target {
			return 0
		}
		if int32(code) < 0 || result == nil {
			result = unsafe.Pointer(failure)
		}
		comCall(w.webview, 32, uintptr(result)) // PostWebMessageAsJson
		return 0
	}
	w.printDone = newCOMHandler(finish)
	w.printRequest = newCOMHandler(func(_ uintptr, args unsafe.Pointer) uintptr {
		request := read(args, 5)
		address, frame := strings.CutPrefix(request, "answer.frame ")
		if w.printing != "" || w.printer.controller != nil || (request != "answer.print" && (!frame || !framePrintURL(origin, address))) {
			return 0
		}
		source := read(args, 3)
		page, err := url.Parse(source)
		if err != nil || page.Scheme != origin.Scheme || page.Host != origin.Host || page.User != nil || (page.Path != "/chat" && page.Path != "/") || source != read(w.webview, 4) {
			return 0
		}
		w.printing = source
		if frame {
			w.printFrame(address, finish)
		} else {
			w.printDocument(w.webview, finish)
		}
		return 0
	})
	var token int64
	comCall(w.webview, 34, w.printRequest.pointer(), uintptr(unsafe.Pointer(&token))) // add_WebMessageReceived
}
