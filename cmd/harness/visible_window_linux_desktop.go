//go:build linux && cgo && linuxdesktop

package main

import "harness/internal/hostplatform"

func visibleWindowOf(int) bool { return hostplatform.NativeWindowVisible() }
