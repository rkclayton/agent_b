//go:build !windows

package main

func watchSessionEnd(string, func(string), func()) uintptr { return 0 }

func launchedInstanceReady(string, runMarker) bool { return false }

func verifiedExistingInstance(string, string, bool) (int, bool) { return 0, false }
