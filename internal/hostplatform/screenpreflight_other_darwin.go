//go:build darwin && (!cgo || !macdesktop)

package hostplatform

// ScreenRecordingAllowed reports that the preflight could not run: this build
// has neither cgo nor the desktop bundle, so nothing answers for Screen
// Recording and callers keep their previous behaviour.
func ScreenRecordingAllowed() (allowed, known bool) { return false, false }