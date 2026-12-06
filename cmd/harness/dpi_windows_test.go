//go:build windows

package main

import (
	"syscall"
	"testing"
	"unsafe"
)

// Item 34b check 7: the process is per-monitor DPI aware before any window,
// so windows report their real DPI instead of 96 and text is not stretched.
func TestProcessIsPerMonitorDPIAware34b(t *testing.T) {
	getAwareness := syscall.NewLazyDLL("shcore.dll").NewProc("GetProcessDpiAwareness")
	if getAwareness.Find() != nil {
		t.Skip("GetProcessDpiAwareness is not available")
	}
	var awareness uint32
	if result, _, _ := getAwareness.Call(0, uintptr(unsafe.Pointer(&awareness))); result != 0 {
		t.Fatalf("GetProcessDpiAwareness failed: %#x", result)
	}
	if awareness != 2 { // PROCESS_PER_MONITOR_DPI_AWARE
		t.Fatalf("process DPI awareness %d, want per-monitor (2); declaration %q", awareness, declareDPIAwareness())
	}
	if scaled := systemScale(1280); scaled < 1280 {
		t.Fatalf("default width scaled down: %d", scaled)
	}
}
