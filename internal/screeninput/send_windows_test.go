//go:build windows && (amd64 || arm64)

package screeninput

import (
	"testing"
	"unsafe"
)

func TestWin64Layout(t *testing.T) {
	if unsafe.Sizeof(input{}) != 40 || unsafe.Offsetof(input{}.x) != 8 {
		t.Fatal("Win64 INPUT layout")
	}
	for _, tc := range []struct {
		event Event
		kind  uint32
		flags uint32
	}{
		{Event{Action: Move, X: -1919, Y: 19}, 0, 0xe001},
		{Event{Action: Press, Value: 1}, 0, 8},
		{Event{Action: Release, Value: 1}, 0, 16},
		{Event{Action: Wheel, Value: -120}, 0, 0x800},
		{Event{Action: Down, Value: 37}, 1, 1},
		{Event{Action: Up, Value: 37}, 1, 3},
		{Event{Action: TextDown, Value: 0x2705}, 1, 4},
		{Event{Action: TextUp, Value: 0x2705}, 1, 6},
	} {
		got := native(tc.event, -1920, 0, 3840, 1080)
		flags := got.flags
		if got.kind == 1 {
			flags = uint32(got.y)
		}
		if got.kind != tc.kind || flags != tc.flags {
			t.Fatal(got)
		}
		if tc.event.Action == Move && (got.x*3840/65536 != 1 || got.y*1080/65536 != 19) {
			t.Fatal("pixel")
		}
	}
}
