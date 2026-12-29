//go:build darwin && cgo && macdesktop

package hostplatform

/*
#cgo LDFLAGS: -framework CoreGraphics
int agentb_screen_preflight(void);
*/
import "C"

// ScreenRecordingAllowed reports what macOS says about this process's Screen
// Recording permission. allowed and known are true when the system answers
// yes; allowed false with known true when it refuses. known is false when
// the check could not run at all, and a caller then keeps its previous
// behaviour rather than guessing. JXA cannot reach this function, so the
// question is asked natively.
func ScreenRecordingAllowed() (allowed, known bool) {
	switch C.agentb_screen_preflight() {
	case 1:
		return true, true
	case 0:
		return false, true
	default:
		return false, false
	}
}