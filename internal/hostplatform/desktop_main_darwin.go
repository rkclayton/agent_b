//go:build darwin && cgo && macdesktop

package hostplatform

/*
#include "desktop_unix.h"
*/
import "C"

import (
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
)

func init() { runtime.LockOSThread() }

func RunMain(run func()) {
	// Finder launches the bundle without arguments. Give the desktop its own
	// data and an ephemeral loopback listener, beside a running headless host.
	if len(os.Args) == 1 {
		if root, err := os.UserConfigDir(); err == nil {
			os.Args = append(os.Args, "--window", "--data-root", filepath.Join(root, "agentb-desktop"))
		}
	}
	if slices.Contains(os.Args[1:], "--version") {
		run()
		return
	}
	go func() { run(); os.Exit(0) }()
	C.agentb_desktop_main()
}

//export agentbWindowShown
func agentbWindowShown() { log.Print("WKWebView window visible") }

//export agentbWindowPageLoaded
func agentbWindowPageLoaded() { log.Print("WKWebView shared app page loaded") }
