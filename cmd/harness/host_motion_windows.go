package main

import (
	"log"
	"syscall"
	"unsafe"
)

var (
	motionGDI            = syscall.NewLazyDLL("gdi32.dll")
	makeMotionRegion     = motionGDI.NewProc("CreateRectRgn")
	offsetMotionRegion   = motionGDI.NewProc("OffsetRgn")
	setMotionRegion      = motionGDI.NewProc("SetRectRgn")
	subtractMotionRegion = motionGDI.NewProc("CombineRgn")
	freeMotionRegion     = motionGDI.NewProc("DeleteObject")
	windowFrameAttribute = syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
	motionWindowStyle    = user32.NewProc("GetWindowLongW")
	motionWindowRegion   = user32.NewProc("GetWindowRgn")
	motionClientOrigin   = user32.NewProc("MapWindowPoints")
)

const hideAnimationScript = "document.documentElement?.setAttribute('data-host-hidden','')"

// A WebView2 controller can report a visible document after put_IsVisible(FALSE).
// Use a separate attribute so a browser visibility event cannot undo the host pause.
func (w *hostWindow) setMotionHidden(hidden bool) {
	if w.webview == nil || w.motionHidden == hidden {
		return
	}
	action := "document.documentElement?.removeAttribute('data-host-hidden')"
	if hidden {
		action = hideAnimationScript
	}
	script, _ := syscall.UTF16PtrFromString(action)
	if hr := comCall(w.webview, 29, uintptr(unsafe.Pointer(script)), 0); hr != 0 {
		log.Printf("WebView2 animation visibility failed (0x%X)", uint32(hr))
		return
	}
	w.motionHidden = hidden
}

func (w *hostWindow) syncMotion() {
	if w.webview == nil {
		return
	}
	w.setMotionHidden(!isHostVisible(w.hwnd) || isMinimized(w.hwnd) || hostCovered(w.hwnd))
}

// Subtract opaque frames in front of the client. Use visible frame bounds
// (without the invisible resize border). Unknown shapes stay conservative.
func hostCovered(hwnd uintptr) bool {
	if foregroundWindow() == hwnd {
		return false
	}
	var client rect
	if ok, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&client))); ok == 0 {
		return false
	}
	motionClientOrigin.Call(hwnd, 0, uintptr(unsafe.Pointer(&client)), 2)
	current := hwnd
	return coveredMotionArea(client, func(cover uintptr) (bool, bool) {
		current, _, _ = procGetWindow.Call(current, 3) // GW_HWNDPREV
		if current == 0 || current == hwnd {
			return false, false
		}
		return readMotionFrame(current, cover), true
	})
}

func coveredMotionArea(client rect, next func(uintptr) (bool, bool)) bool {
	remaining, _, _ := makeMotionRegion.Call(uintptr(client.left), uintptr(client.top), uintptr(client.right), uintptr(client.bottom))
	if remaining == 0 {
		return false
	}
	defer freeMotionRegion.Call(remaining)
	cover, _, _ := makeMotionRegion.Call(0, 0, 0, 0)
	if cover == 0 {
		return false
	}
	defer freeMotionRegion.Call(cover)
	// GetWindow can repeat during a concurrent Z-order change.
	for i := 0; i < 256; i++ {
		opaque, more := next(cover)
		if !more {
			return false
		}
		if !opaque {
			continue
		}
		kind, _, _ := subtractMotionRegion.Call(remaining, remaining, cover, 4) // RGN_DIFF
		if kind <= 1 {
			return kind == 1
		}
	}
	return false
}

func readMotionFrame(current, cover uintptr) bool {
	if !isHostVisible(current) || isMinimized(current) {
		return false
	}
	style, _, _ := motionWindowStyle.Call(current, ^uintptr(19)) // GWL_EXSTYLE
	if style&(0x80000|0x20) != 0 {
		return false
	} // layered or transparent
	var cloaked uint32
	if hr, _, _ := windowFrameAttribute.Call(current, 14, uintptr(unsafe.Pointer(&cloaked)), 4); hr != 0 || cloaked != 0 {
		return false
	}
	var frame rect
	if kind, _, _ := motionWindowRegion.Call(current, cover); kind != 0 {
		if ok, _, _ := procGetWindowRect.Call(current, uintptr(unsafe.Pointer(&frame))); ok == 0 {
			return false
		}
		result, _, _ := offsetMotionRegion.Call(cover, uintptr(frame.left), uintptr(frame.top))
		return result != 0
	}
	if hr, _, _ := windowFrameAttribute.Call(current, 9, uintptr(unsafe.Pointer(&frame)), unsafe.Sizeof(frame)); hr != 0 {
		return false
	}
	return setMotionFrame(cover, frame)
}

func setMotionFrame(cover uintptr, frame rect) bool {
	ok, _, _ := setMotionRegion.Call(cover, uintptr(frame.left), uintptr(frame.top), uintptr(frame.right), uintptr(frame.bottom))
	return ok != 0
}
