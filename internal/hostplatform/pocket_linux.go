package hostplatform

import "errors"

// The Linux host has no desktop clipboard or capture provider yet.
func PocketClipboardAvailable() bool { return false }
func PocketScreenAvailable() bool    { return false }
func ReadPocketClipboard() (PocketClipboard, error) {
	return PocketClipboard{}, errors.New("clipboard_busy")
}
func WritePocketClipboard(string) error          { return errors.New("clipboard_busy") }
func ReadPocketScreen(int) (PocketScreen, error) { return PocketScreen{}, errors.New("no_screen") }
