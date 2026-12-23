//go:build !windows && (!linux || !cgo || !linuxdesktop)

package main

func visibleWindowOf(int) bool { return true }
