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

type PocketDisplay struct {
	Display int     `json:"display"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Scale   float64 `json:"scale"`
	Primary bool    `json:"primary"`
}

// ReadPocketScreen uses index zero to enumerate without capturing.
type PocketScreen struct {
	Screens  []PocketDisplay `json:"screens"`
	MIME     string          `json:"mime"`
	Width    int             `json:"width"`
	Height   int             `json:"height"`
	Display  int             `json:"display"`
	Displays int             `json:"displays"`
	At       time.Time       `json:"at"`
	Content  string          `json:"content"`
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
	if len(screen.Screens) == 0 {
		return PocketScreen{}, errors.New("no_screen")
	}
	if screen.Display == 0 {
		return screen, nil
	}
	data, err := encoding.DecodeString(screen.Content)
	if err != nil || len(data) < 8 || string(data[:8]) != "\x89PNG\r\n\x1a\n" || screen.Width < 1 || screen.Height < 1 {
		return PocketScreen{}, errors.New("no_screen")
	}
	screen.Content = base64.RawURLEncoding.EncodeToString(data)
	screen.MIME = "image/png"
	screen.At = at.UTC()
	return screen, nil
}
