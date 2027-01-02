package main

import "testing"

func TestCoveredMotionArea(t *testing.T) {
	client := rect{-100, 10, 100, 100}
	left, right := rect{-200, 0, 0, 120}, rect{0, 0, 160, 110}
	for _, tc := range []struct {
		name   string
		frames []rect
		want   bool
	}{
		{"uncovered", nil, false}, {"partial", []rect{left}, false},
		{"two windows", []rect{left, right}, true},
		{"one pixel still visible", []rect{left, {1, 0, 160, 110}}, false},
		{"overlapping", []rect{right, {-120, 0, 2, 100}}, true},
		{"one window", []rect{client}, true},
	} {
		frames := tc.frames
		got := coveredMotionArea(client, func(region uintptr) (bool, bool) {
			if len(frames) == 0 {
				return false, false
			}
			frame := frames[0]
			frames = frames[1:]
			return setMotionFrame(region, frame), true
		})
		if got != tc.want {
			t.Errorf("%s: covered=%t", tc.name, got)
		}
	}
}
