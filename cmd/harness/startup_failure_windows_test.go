//go:build windows

package main

import (
	"slices"
	"syscall"
	"testing"
	"unsafe"
)

// Items 2x0, 3cx: the failure window says one plain sentence with its action and
// keeps the report behind Details. It is built hidden and destroyed, so the test
// never puts it on the screen.
func TestStartupFailureWindowSaysWhatToDoAndHidesTheReport3cx(t *testing.T) {
	findChild := user32.NewProc("FindWindowExW")
	getText := user32.NewProc("GetWindowTextW")
	getStyle := user32.NewProc("GetWindowLongW")
	hwnd := createStartupFailureWindow("Agent_b could not start.\r\nTry again.", "config: broken\r\n", false)
	if hwnd == 0 {
		t.Fatal("the failure window was not created")
	}
	defer procDestroyWindow.Call(hwnd)
	type control struct {
		text  string
		shown bool
	}
	read := func(class string) (all []control) {
		name, _ := syscall.UTF16PtrFromString(class)
		for child := uintptr(0); ; {
			child, _, _ = findChild.Call(hwnd, child, uintptr(unsafe.Pointer(name)), 0)
			if child == 0 {
				return all
			}
			buffer := make([]uint16, 512)
			getText.Call(child, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
			style, _, _ := getStyle.Call(child, ^uintptr(15)) // GWL_STYLE
			all = append(all, control{syscall.UTF16ToString(buffer), style&wsVisible != 0})
		}
	}
	check := func(open bool) {
		t.Helper()
		if got := read("STATIC"); len(got) != 1 || got[0] != (control{"Agent_b could not start.\r\nTry again.", true}) {
			t.Fatalf("sentence = %+v", got)
		}
		if got := read("EDIT"); len(got) != 1 || got[0] != (control{"config: broken\r\n", open}) {
			t.Fatalf("report, open=%v: %+v", open, got)
		}
		want := []control{{"Try again", true}, {"Details", true}, {"Copy", open}}
		if got := read("BUTTON"); !slices.Equal(got, want) {
			t.Fatalf("buttons = %+v, want %+v", got, want)
		}
	}
	check(false)
	procSendMessage.Call(hwnd, wmCommand, startupFailureDetailsID, 0)
	check(true)
	procSendMessage.Call(hwnd, wmCommand, startupFailureDetailsID, 0)
	check(false)
}
