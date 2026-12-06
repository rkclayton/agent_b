//go:build windows

package main

import "syscall"

// Item 34b check 7: the process declares per-monitor (v2) DPI awareness before
// any window exists. Without it Windows treated every window as 96 DPI and
// stretched its bitmap at 125–175% scaling, which is why text was fuzzy. The
// calls fall back in order for older Windows; a failure leaves the system
// default and is not fatal.
var (
	procSetProcessDpiAwarenessContext = syscall.NewLazyDLL("user32.dll").NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDpiAwareness        = syscall.NewLazyDLL("shcore.dll").NewProc("SetProcessDpiAwareness")
	procSetProcessDPIAware            = syscall.NewLazyDLL("user32.dll").NewProc("SetProcessDPIAware")
)

// dpiAwarenessPerMonitorV2 is DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, (HANDLE)-4.
const dpiAwarenessPerMonitorV2 = ^uintptr(3)

func init() { declareDPIAwareness() }

// declareDPIAwareness returns which declaration took effect, for the record.
func declareDPIAwareness() string {
	if procSetProcessDpiAwarenessContext.Find() == nil {
		if ok, _, _ := procSetProcessDpiAwarenessContext.Call(dpiAwarenessPerMonitorV2); ok != 0 {
			return "per-monitor-v2"
		}
	}
	if procSetProcessDpiAwareness.Find() == nil {
		if result, _, _ := procSetProcessDpiAwareness.Call(2); result == 0 { // PROCESS_PER_MONITOR_DPI_AWARE
			return "per-monitor"
		}
	}
	if procSetProcessDPIAware.Find() == nil {
		if ok, _, _ := procSetProcessDPIAware.Call(); ok != 0 {
			return "system"
		}
	}
	return "unaware"
}
