package screeninput

import (
	"slices"
	"testing"
)

func TestGestureBatches(t *testing.T) {
	s := Screen{Display: 1, Width: 1920, Height: 1080, FrameWidth: 1920, FrameHeight: 1080}
	var got []Event
	submit := func(_ Screen, b []Event) error { got = b; return nil }
	x, y := 0, 1079
	for _, tc := range []struct {
		gesture Gesture
		want    []Action
	}{
		{Gesture{Kind: "double_tap", X: &x, Y: &y}, []Action{Move, Press, Release, Press, Release}},
		{Gesture{Kind: "long_press", X: &x, Y: &y}, []Action{Move, Press, Release}},
		{Gesture{Kind: "key", Key: "Tab", Modifiers: []string{"Ctrl", "Shift"}}, []Action{Down, Down, Down, Up, Up, Up}},
		{Gesture{Kind: "text", Text: "🍎"}, []Action{TextDown, TextUp, TextDown, TextUp}},
	} {
		if err := s.Apply(tc.gesture, submit); err != nil {
			t.Fatal(err)
		}
		var actions []Action
		for _, e := range got {
			actions = append(actions, e.Action)
		}
		if !slices.Equal(actions, tc.want) {
			t.Fatal(actions)
		}
		if tc.gesture.Kind == "key" && (got[5].Value != 17 || got[4].Value != 16 || got[2].Value != 9) {
			t.Fatal(got)
		}
		if tc.gesture.Kind == "long_press" && got[1].Value != 1 {
			t.Fatal(got)
		}
	}
	bad := 1920
	for _, g := range []Gesture{{Kind: "pinch"}, {Kind: "tap", X: &bad, Y: &y}, {Kind: "drag", X: &x, Y: &y}, {Kind: "key", Key: "Raw"}, {Kind: "key", Key: "Tab", Modifiers: []string{"Ctrl", "Ctrl"}}, {Kind: "text", Text: "x", X: &x}} {
		if s.Apply(g, submit) != ErrGesture {
			t.Fatal("accepted malformed gesture")
		}
	}
	for p := -2560; p < 1920; p++ {
		if int(normalized(p, -2560, 4480))*4480/65536-2560 != p {
			t.Fatal(p)
		}
	}
}
