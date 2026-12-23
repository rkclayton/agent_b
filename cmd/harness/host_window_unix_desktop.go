//go:build cgo && ((linux && linuxdesktop) || (darwin && macdesktop))

package main

import (
	"harness/internal/hostplatform"
)

func runHostWindow(url, userDataDir, title, applicationRoot string) error {
	return hostplatform.RunNativeWindow(url, userDataDir, title, func() bool {
		return appCloseGuard == nil || appCloseGuard("window")
	})
}

func requestHostWindowAction(action, title string) bool {
	return hostplatform.NativeWindowAction(action, title)
}
func hostWindowAvailable() (string, error) { return hostplatform.NativeWindowAvailable() }
func raiseHostWindow() bool                { return hostplatform.NativeWindowAction("raise", "") }
