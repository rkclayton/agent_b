//go:build windows && (amd64 || arm64)

package screeninput

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var user = windows.NewLazySystemDLL("user32.dll")
var send = user.NewProc("SendInput")
var metric = user.NewProc("GetSystemMetrics")
var foreground = user.NewProc("GetForegroundWindow")
var fromWindow = user.NewProc("MonitorFromWindow")
var fromPoint = user.NewProc("MonitorFromPoint")
var monitorInfo = user.NewProc("GetMonitorInfoW")

// INPUT on Win64 consists of a padded DWORD and a 32-byte union.
type input struct {
	kind, pad                uint32
	x, y                     int32
	data, flags, stamp, pad2 uint32
	extra                    uintptr
}

func systemMetric(index int) int {
	v, _, _ := metric.Call(uintptr(index))
	return int(int32(v))
}
func native(e Event, x, y, w, h int) input {
	var item input
	switch e.Action {
	case Move:
		item.flags = 0x8000 | 0x4000 | 0x2000 | 1 // absolute, virtual desktop, no coalescing
		item.x = normalized(e.X, x, w)
		item.y = normalized(e.Y, y, h)
	case Press, Release:
		item.flags = 2
		if e.Value == 1 {
			item.flags = 8
		}
		if e.Action == Release {
			item.flags <<= 1
		}
	case Wheel:
		item.flags = 0x800
		item.data = uint32(e.Value)
	case Down, Up, TextDown, TextUp:
		item.kind = 1
		// In KEYBDINPUT the virtual key and scan code occupy the first
		// four bytes and the flags occupy the next four.
		if e.Action == TextDown || e.Action == TextUp {
			item.x = int32(e.Value) << 16
			item.y = 4
		} else {
			item.x = int32(e.Value)
			if e.Value == 46 || e.Value == 91 || e.Value >= 37 && e.Value <= 40 {
				item.y = 1
			}
		}
		if e.Action == Up || e.Action == TextUp {
			item.y |= 2
		}
	}
	return item
}

// Send runs on the capture thread with physical pixel awareness. Do not
// change desktops, activate a window, or retry an input refused by Windows.
func Send(s Screen, events []Event) error {
	var session uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil || session == 0 || session != windows.WTSGetActiveConsoleSessionId() {
		return ErrSession
	}
	point := uintptr(uint32(s.X)) | uintptr(uint32(s.Y))<<32
	monitor, _, _ := fromPoint.Call(point, 0)
	var info struct {
		size                     uint32
		left, top, right, bottom int32
		rest                     [5]uint32
	}
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, _ := monitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info))); ok == 0 || int(info.left) != s.X || int(info.top) != s.Y || int(info.right-info.left)&^1 != s.Width || int(info.bottom-info.top)&^1 != s.Height {
		return ErrDisplay
	}
	if len(events) == 0 {
		return ErrGesture
	}
	if events[0].Action != Move {
		window, _, _ := foreground.Call()
		active, _, _ := fromWindow.Call(window, 0)
		if window == 0 || active != monitor {
			return ErrDisplay
		}
	}
	x, y, w, h := systemMetric(76), systemMetric(77), systemMetric(78), systemMetric(79)
	if w <= 0 || h <= 0 {
		return ErrDisplay
	}
	batch := make([]input, len(events))
	for i, e := range events {
		batch[i] = native(e, x, y, w, h)
	}
	n, _, _ := send.Call(uintptr(len(batch)), uintptr(unsafe.Pointer(&batch[0])), unsafe.Sizeof(input{}))
	if n != uintptr(len(batch)) {
		return ErrWindows
	}
	return nil
}
