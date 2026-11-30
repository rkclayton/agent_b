//go:build !windows

package main

// Elsewhere there is no message box and the log is the whole of the report.
func showInstallFailure(string, string) {}

// showInstallNotice: elsewhere the log is the whole of the report.
func showInstallNotice(string, string) {}

// visibleWindowOf: elsewhere there is no window to look for.
func visibleWindowOf(int) bool { return true }

func showInstallStatus(string) (func(string), func()) { return func(string) {}, func() {} }
