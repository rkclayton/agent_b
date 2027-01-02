package web

import (
	"harness/internal/broker"
	"harness/internal/hostplatform"
	"harness/internal/screeninput"
	"testing"
	"unicode/utf16"
)

type touchWindow struct {
	watchFixture
	screen screeninput.Screen
	refuse error
	events []screeninput.Event
}

func (w *touchWindow) Touch(g screeninput.Gesture) error {
	return w.screen.Apply(g, func(s screeninput.Screen, b []screeninput.Event) error {
		if w.refuse != nil {
			return w.refuse
		}
		w.events = b
		return nil
	})
}
func TestPhoneTouch(t *testing.T) {
	for i, screen := range []screeninput.Screen{
		{Display: 1, Width: 1920, Height: 1080, FrameWidth: 1920, FrameHeight: 1080},
		{Display: 2, X: -2560, Y: -200, Width: 2560, Height: 1440, FrameWidth: 1280, FrameHeight: 720},
	} {
		f := newPhoneAccessFixture(t)
		w := &touchWindow{screen: screen}
		w.frames = make(chan []byte, 8)
		w.direct.Store(true)
		f.stream.watchLink = func() watchTransport { return &w.watchFixture }
		f.server.watch.open = func(id int) (hostplatform.ScreenWatch, error) {
			if id != screen.Display {
				return nil, screeninput.ErrDisplay
			}
			return w, nil
		}
		tap := map[string]any{"stream": "s", "seq": 1, "gesture": "tap", "x": 4, "y": 8}
		if f.request("screen.touch", tap, 409)["error"] != broker.DirectRouteRequired {
			t.Fatal("without Watch")
		}
		f.requestID("s", "screen.watch", map[string]any{"action": "start", "display": screen.Display}, 200)
		f.request("screen.touch", tap, 200)
		x, y := 4, 8
		if i == 1 {
			x, y = -2551, -183
		}
		if len(w.events) != 3 || w.events[0].X != x || w.events[0].Y != y {
			t.Fatal(w.events)
		}
		f.request("screen.touch", tap, 400)
		f.request("screen.touch", map[string]any{"stream": "s", "seq": 2, "gesture": "drag", "x": 1, "y": 2, "end_x": 4, "end_y": 8}, 200)
		if w.events[17].X != x || w.events[17].Y != y || w.events[18].Action != screeninput.Release {
			t.Fatal(w.events)
		}
		f.request("screen.touch", map[string]any{"stream": "s", "seq": 3, "gesture": "scroll", "x": 4, "y": 8, "wheel": -2}, 200)
		if w.events[0].X != x || w.events[0].Y != y || w.events[1].Value != -240 {
			t.Fatal(w.events)
		}
		f.request("screen.touch", map[string]any{"stream": "s", "seq": 4, "gesture": "text", "text": "Hello 🍎"}, 200)
		var text []uint16
		for _, e := range w.events {
			if e.Action == screeninput.TextDown {
				text = append(text, uint16(e.Value))
			}
		}
		if string(utf16.Decode(text)) != "Hello 🍎" {
			t.Fatal(text)
		}
		for seq, err := range []error{screeninput.ErrDesktop, screeninput.ErrSession, screeninput.ErrDisplay, screeninput.ErrWindows} {
			w.refuse = err
			tap["seq"] = seq + 5
			if f.request("screen.touch", tap, 409)["error"] != "screen_unavailable" {
				t.Fatal(err)
			}
		}
		f.request("screen.watch", map[string]any{"action": "stop", "stream": "s"}, 200)
	}
}
