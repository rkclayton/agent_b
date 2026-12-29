package hostplatform

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const PocketClipboardMax = 1 << 20

type PocketClipboard struct {
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
}

type PocketScreen struct {
	MIME     string    `json:"mime"`
	Width    int       `json:"width"`
	Height   int       `json:"height"`
	Display  int       `json:"display"`
	Displays int       `json:"displays"`
	At       time.Time `json:"at"`
	Content  string    `json:"content"`
}

func replacePocketDisplay(script, index string) string {
	return strings.ReplaceAll(script, "DISPLAY_INDEX", index)
}

func decodePocketScreen(out []byte, encoding *base64.Encoding, at time.Time) (PocketScreen, error) {
	var screen PocketScreen
	if json.Unmarshal(out, &screen) != nil {
		switch strings.TrimSpace(string(out)) {
		case "no_screen", "screen_locked", "invalid_body", "recording_refused":
			return screen, errors.New(strings.TrimSpace(string(out)))
		}
		return screen, errors.New("no_screen")
	}
	data, err := encoding.DecodeString(screen.Content)
	if err != nil || len(data) > 4<<20 || len(data) == 0 || screen.Width < 1 || screen.Height < 1 || max(screen.Width, screen.Height) > 2560 {
		return PocketScreen{}, errors.New("no_screen")
	}
	screen.Content = base64.RawURLEncoding.EncodeToString(data)
	screen.MIME = "image/jpeg"
	screen.At = at.UTC()
	return screen, nil
}
