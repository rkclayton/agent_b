//go:build !windows

package main

func startDesktopTray(uintptr, func(), func(), func()) func() { return func() {} }
