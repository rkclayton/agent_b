//go:build darwin && cgo && macdesktop

package hostplatform

import "testing"

// The system always answers the preflight for a process, granted or refused.
func TestScreenRecordingPreflightAnswers3m9(t *testing.T) {
	allowed, known := ScreenRecordingAllowed()
	if !known {
		t.Fatal("macOS did not answer the screen-recording preflight")
	}
	t.Logf("screen recording allowed: %v", allowed)
}