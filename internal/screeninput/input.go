// Package screeninput maps user gestures in a video frame onto one physical
// monitor. A complete gesture is submitted together, including releases.
package screeninput

import (
	"errors"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	ErrGesture = errors.New("invalid_body")
	ErrDesktop = errors.New("desktop")
	ErrSession = errors.New("session")
	ErrDisplay = errors.New("display")
	ErrWindows = errors.New("windows")
)

type Screen struct {
	Display                 int
	X, Y, Width, Height     int
	FrameWidth, FrameHeight int
}
type Gesture struct {
	Kind      string   `json:"gesture"`
	X         *int     `json:"x,omitempty"`
	Y         *int     `json:"y,omitempty"`
	EndX      *int     `json:"end_x,omitempty"`
	EndY      *int     `json:"end_y,omitempty"`
	Wheel     int      `json:"wheel,omitempty"`
	Text      string   `json:"text,omitempty"`
	Key       string   `json:"key,omitempty"`
	Modifiers []string `json:"modifiers,omitempty"`
}
type Action byte

const (
	Move Action = iota
	Press
	Release
	Wheel
	Down
	Up
	TextDown
	TextUp
)

type Event struct {
	Action Action
	X, Y   int
	Value  int
}
type Submit func(Screen, []Event) error

func (s Screen) point(x, y *int) (int, int, bool) {
	if x == nil || y == nil || *x < 0 || *y < 0 || *x >= s.FrameWidth || *y >= s.FrameHeight {
		return 0, 0, false
	}
	return s.X + (*x*2+1)*s.Width/(2*s.FrameWidth), s.Y + (*y*2+1)*s.Height/(2*s.FrameHeight), true
}
func (s Screen) Apply(g Gesture, submit Submit) error {
	if s.Display < 1 || s.Width <= 0 || s.Height <= 0 || s.FrameWidth <= 0 || s.FrameHeight <= 0 {
		return ErrDisplay
	}
	var batch []Event
	add := func(kind Action, v int) { batch = append(batch, Event{Action: kind, Value: v}) }
	move := func(x, y int) { batch = append(batch, Event{Action: Move, X: x, Y: y}) }
	if g.Kind != "drag" && (g.EndX != nil || g.EndY != nil) || g.Kind != "scroll" && g.Wheel != 0 ||
		g.Kind != "text" && g.Text != "" || g.Kind != "key" && (g.Key != "" || len(g.Modifiers) > 0) ||
		(g.Kind == "text" || g.Kind == "key") && (g.X != nil || g.Y != nil) {
		return ErrGesture
	}
	switch g.Kind {
	case "text":
		if g.Text == "" || !utf8.ValidString(g.Text) || utf8.RuneCountInString(g.Text) > 256 || strings.ContainsRune(g.Text, 0) {
			return ErrGesture
		}
		for _, unit := range utf16.Encode([]rune(g.Text)) {
			add(TextDown, int(unit))
			add(TextUp, int(unit))
		}
	case "key":
		key := map[string]int{"Esc": 27, "Tab": 9, "Del": 46, "Enter": 13, "Left": 37, "Up": 38, "Right": 39, "Down": 40}[g.Key]
		if len(g.Key) == 1 {
			c := g.Key[0]
			if c >= 'a' && c <= 'z' {
				c -= 32
			}
			if c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
				key = int(c)
			}
		}
		if key == 0 || len(g.Modifiers) > 4 {
			return ErrGesture
		}
		mods := map[string]int{"Ctrl": 17, "Shift": 16, "Alt": 18, "Win": 91}
		for _, name := range g.Modifiers {
			if mods[name] == 0 {
				return ErrGesture
			}
			add(Down, mods[name])
			delete(mods, name)
		}
		add(Down, key)
		for i := len(batch) - 1; i >= 0; i-- {
			add(Up, batch[i].Value)
		}
	case "tap", "double_tap", "long_press", "drag", "scroll":
		x, y, ok := s.point(g.X, g.Y)
		if !ok {
			return ErrGesture
		}
		move(x, y)
		switch g.Kind {
		case "scroll":
			if g.Wheel == 0 || g.Wheel > 12 || g.Wheel < -12 {
				return ErrGesture
			}
			add(Wheel, g.Wheel*120)
		case "drag":
			endX, endY, ok := s.point(g.EndX, g.EndY)
			if !ok {
				return ErrGesture
			}
			add(Press, 0)
			for i := 1; i <= 16; i++ {
				move(x+(endX-x)*i/16, y+(endY-y)*i/16)
			}
			add(Release, 0)
		case "long_press":
			add(Press, 1)
			add(Release, 1)
		default:
			add(Press, 0)
			add(Release, 0)
			if g.Kind == "double_tap" {
				add(Press, 0)
				add(Release, 0)
			}
		}
	default:
		return ErrGesture
	}
	return submit(s, batch)
}

// Windows maps the full virtual desktop onto the unsigned 16-bit range.
func normalized(pixel, start, size int) int32 { return int32(((pixel-start)*65536 + 32768) / size) }
