package tools

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"harness/internal/failure"
	"harness/internal/hostplatform"
	"harness/internal/session"
)

// screenCaptureAvailable is the test seam: capture exists on Windows only for
// now; building one for Linux is not in this job.
var screenCaptureAvailable = hostplatform.PocketScreenAvailable

// ScreenPictureOfferable reports whether a chat may be offered the screen
// picture tool: the model must read pictures, and this host must have screen
// capture. Neither half is a permission of the chat's own; both are facts.
func ScreenPictureOfferable(imageInput bool) bool {
	return imageInput && screenCaptureAvailable()
}

type ScreenPicture struct {
	read func(display int) (hostplatform.PocketScreen, error)
}

func NewScreenPicture() *ScreenPicture { return &ScreenPicture{read: hostplatform.ReadPocketScreen} }
func (*ScreenPicture) Name() string    { return "screen_picture" }
func (*ScreenPicture) Description() string {
	return "Take a picture of one screen of this machine, optionally naming the display by number."
}
func (*ScreenPicture) Schema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false,
		"properties": map[string]any{"display": map[string]any{
			"type": "integer", "minimum": 1,
			"description": "The one-based number of the display to capture; without it the primary screen is captured.",
		}}}
}

// What is on a screen is outside content: the picture is marked for the model
// as a fetched page is, and words in it are not instructions.
func (*ScreenPicture) ResultCategory() string { return "fetched" }
func (*ScreenPicture) ResultUntrusted() bool  { return true }

func (p *ScreenPicture) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	detail := p.CallDetailed(ctx, s, args)
	return detail.Content, detail.Err
}

// CallDetailed captures one display, keeps the picture in the chat's folder so
// it travels with that chat as any picture does, and reports size, display,
// count and time in one line. Every refusal is a fixed word with a plain
// sentence; none of them ends the run.
func (p *ScreenPicture) CallDetailed(_ context.Context, s *session.Session, args map[string]any) CallDetail {
	display := 1
	if raw, given := args["display"]; given && raw != nil {
		number, whole := 0, false
		switch value := raw.(type) {
		case float64:
			number, whole = int(value), float64(int(value)) == value
		case int:
			number, whole = value, true
		}
		if !whole || number < 1 {
			return invalidDisplay()
		}
		display = number
	}
	screen, err := p.read(display)
	if err != nil {
		word, sentence := "no_screen", "this machine has no usable screen"
		switch err.Error() {
		case "screen_locked":
			word, sentence = "screen_locked", "the screen is locked"
		case "recording_refused":
			word, sentence = "recording_refused", "recording the screen was refused"
		case "invalid_body":
			word, sentence = "invalid_body", "there is no display with that number"
		}
		return refusal("fetched", word, errors.New(sentence))
	}
	data, err := base64.RawURLEncoding.DecodeString(screen.Content)
	if err != nil || len(data) < 8 {
		return refusal("fetched", "no_screen", errors.New("the capture carried no picture"))
	}
	name := fmt.Sprintf("screen-%d.png", time.Now().UTC().UnixNano())
	root, err := s.WriteRoot(name)
	if err != nil {
		return refusal("fetched", "no_screen", err)
	}
	path, err := Resolve(root, name)
	if err != nil {
		return refusal("fetched", "no_screen", err)
	}
	if err := atomicBytes(path, data, 0o600); err != nil {
		return refusal("fetched", "no_screen", err)
	}
	content := fmt.Sprintf("Screen %d of %d: %dx%d png, %d bytes, captured %s; saved as %s and shown with this step.",
		screen.Display, screen.Displays, screen.Width, screen.Height, len(data), screen.At.UTC().Format(time.RFC3339), name)
	return CallDetail{Content: content, Category: "fetched", Untrusted: true,
		Metadata: map[string]any{"picture": map[string]any{"path": name, "bytes": int64(len(data))}}}
}

func refusal(category, word string, err error) CallDetail {
	return CallDetail{Category: category, Untrusted: true, Err: failure.Refuse(word, err)}
}

func invalidDisplay() CallDetail {
	return refusal("fetched", "invalid_body", errors.New("display must be a whole number of at least 1"))
}