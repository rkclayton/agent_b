//go:build !windows && (!linux || !cgo || !linuxdesktop) && (!darwin || !cgo || !macdesktop)

package main

import "fmt"

// the host window is Windows-only, because WebView2 is. Everywhere
// else the browser path is the only path, and says so.
func runHostWindow(url, userDataDir, title, applicationRoot string) error {
	return fmt.Errorf("the headless build has no native window")
}

func requestHostWindowAction(string, string) bool { return false }

func hostWindowAvailable() (string, error) {
	return "", fmt.Errorf("the headless build has no native window")
}

func watchActivation(string, func()) {}

func raiseHostWindow() bool { return false }

func activateExistingInstance(string, string) (int, bool) { return 0, false }
