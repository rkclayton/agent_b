//go:build cgo && ((linux && linuxdesktop) || (darwin && macdesktop))

package main

import "harness/internal/hostplatform"

func visibleWindowOf(int) bool { return hostplatform.NativeWindowVisible() }
