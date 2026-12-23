//go:build !windows && (!linux || !cgo || !linuxdesktop) && (!darwin || !cgo || !macdesktop)

package main

func visibleWindowOf(int) bool { return true }
