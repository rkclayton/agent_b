package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/failure"
	"harness/internal/hostplatform"
	"harness/internal/session"
)

var screenPNG = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 56)...)

func standInScreen(display, displays, width, height int) hostplatform.PocketScreen {
	return hostplatform.PocketScreen{
		Screens:  []hostplatform.PocketDisplay{{Display: 1, Width: 2560, Height: 1440, Primary: true}, {Display: 2, Width: 1920, Height: 1080}},
		MIME:     "image/png",
		Width:    width,
		Height:   height,
		Display:  display,
		Displays: displays,
		At:       time.Date(2027, 1, 2, 13, 31, 5, 0, time.UTC),
		Content:  base64.RawURLEncoding.EncodeToString(screenPNG),
	}
}

// CHECK 1: a two-screen stand-in, display 1 and display 2, and the picture
// reaches the model as metadata the chat keeps, with size, display, count and time.
func TestScreenPictureTakesEitherDisplayOfAStandIn(t *testing.T) {
	var asked []int
	tool := &ScreenPicture{read: func(display int) (hostplatform.PocketScreen, error) {
		asked = append(asked, display)
		if display < 1 || display > 2 {
			return hostplatform.PocketScreen{}, errors.New("invalid_body")
		}
		if display == 1 {
			return standInScreen(1, 2, 2560, 1440), nil
		}
		return standInScreen(2, 2, 1920, 1080), nil
	}}
	item := &session.Session{ID: "fixture-chat", Workspace: t.TempDir()}

	first := tool.CallDetailed(context.Background(), item, map[string]any{"display": float64(1)})
	if first.Err != nil || first.Category != "fetched" || !first.Untrusted {
		t.Fatalf("display 1 = %+v", first)
	}
	for _, want := range []string{"Screen 1 of 2", "2560x1440", "captured 2027-01-02T13:31:05Z"} {
		if !strings.Contains(first.Content, want) {
			t.Fatalf("display 1 content %q lacks %q", first.Content, want)
		}
	}
	picture, _ := first.Metadata["picture"].(map[string]any)
	name, _ := picture["path"].(string)
	if filepath.Base(name) != name || !strings.HasSuffix(name, ".png") {
		t.Fatalf("picture path %q is not one name in the chat's folder", name)
	}
	if picture["bytes"] != int64(len(screenPNG)) {
		t.Fatalf("picture bytes = %v", picture["bytes"])
	}
	kept, err := os.ReadFile(filepath.Join(item.Workspace, name))
	if err != nil || !bytes.HasPrefix(kept, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("the picture was not kept with the chat: %v", err)
	}

	second := tool.CallDetailed(context.Background(), item, map[string]any{"display": 2})
	if second.Err != nil || !strings.Contains(second.Content, "Screen 2 of 2") || !strings.Contains(second.Content, "1920x1080") {
		t.Fatalf("display 2 = %+v", second)
	}

	third := tool.CallDetailed(context.Background(), item, map[string]any{})
	if third.Err != nil || !strings.Contains(third.Content, "Screen 1 of 2") {
		t.Fatalf("no display named = %+v", third)
	}
	if len(asked) != 3 || asked[0] != 1 || asked[1] != 2 || asked[2] != 1 {
		t.Fatalf("displays asked = %v; without one the primary (1) is taken", asked)
	}
}

// CHECK 3: every refusal of IF IT FAILS that part 1 can meet comes back as one
// plain sentence with its fixed word, and an ordinary failed result — none ends
// the run.
func TestScreenPictureRefusalsArePlainSentencesThatLeaveTheRunGoing(t *testing.T) {
	cases := []struct{ word, sentence string }{
		{"no_screen", "this machine has no usable screen"},
		{"screen_locked", "the screen is locked"},
		{"recording_refused", "recording the screen was refused"},
		{"invalid_body", "there is no display with that number"},
	}
	for _, c := range cases {
		tool := &ScreenPicture{read: func(int) (hostplatform.PocketScreen, error) {
			return hostplatform.PocketScreen{}, errors.New(c.word)
		}}
		item := &session.Session{ID: "fixture-chat", Workspace: t.TempDir(), ToolsEnabled: map[string]bool{"screen_picture": true}}
		registry := New(tool)
		outcome := registry.CallDetailed(context.Background(), item, "screen_picture", map[string]any{})
		if outcome.OK || !strings.Contains(outcome.Content, "error: "+c.sentence) {
			t.Fatalf("%s = %+v", c.word, outcome)
		}
		if word, _ := outcome.Metadata["refusal"].(string); word != c.word {
			t.Fatalf("%s refusal word = %q", c.word, word)
		}
		if !failure.ValidRefusal("screen_picture", c.word) || failure.ValidRefusal("read_file", c.word) {
			t.Fatalf("%s is not bound to screen_picture alone", c.word)
		}
	}

	// A display that is not a whole number of at least 1 refuses before any capture.
	captured := false
	tool := &ScreenPicture{read: func(int) (hostplatform.PocketScreen, error) {
		captured = true
		return standInScreen(1, 1, 100, 100), nil
	}}
	item := &session.Session{ID: "fixture-chat", Workspace: t.TempDir(), ToolsEnabled: map[string]bool{"screen_picture": true}}
	for _, bad := range []any{float64(0), float64(-2), float64(1.5), "two", true} {
		outcome := New(tool).CallDetailed(context.Background(), item, "screen_picture", map[string]any{"display": bad})
		if outcome.OK || !strings.Contains(outcome.Content, "display must be a whole number") {
			t.Fatalf("display %v = %+v", bad, outcome)
		}
	}
	if captured {
		t.Fatal("a bad display number reached the capture")
	}
}

// CHECK 2 (decision half): a model without pictures and a host without capture
// are not offered the tool; both together are.
func TestScreenPictureOfferable(t *testing.T) {
	original := screenCaptureAvailable
	t.Cleanup(func() { screenCaptureAvailable = original })
	screenCaptureAvailable = func() bool { return true }
	if !ScreenPictureOfferable(true) || ScreenPictureOfferable(false) {
		t.Fatal("a picture-reading model on a capturing host is not offered")
	}
	screenCaptureAvailable = func() bool { return false }
	if ScreenPictureOfferable(true) {
		t.Fatal("a host without capture is offered the tool")
	}
}

// The capture's own failure words stay fixed: anything unrecognized becomes the
// plain no-screen sentence, never free text.
func TestScreenPictureUnknownCaptureFailureStaysFixed(t *testing.T) {
	tool := &ScreenPicture{read: func(int) (hostplatform.PocketScreen, error) {
		return hostplatform.PocketScreen{}, errors.New("some free-text failure from elsewhere")
	}}
	item := &session.Session{ID: "fixture-chat", Workspace: t.TempDir()}
	detail := tool.CallDetailed(context.Background(), item, map[string]any{})
	if detail.Err == nil || !strings.Contains(detail.Err.Error(), "this machine has no usable screen") {
		t.Fatalf("unknown failure = %+v", detail)
	}
	if word := failure.Refusal(detail.Err); word != "no_screen" {
		t.Fatalf("word = %q", word)
	}
}