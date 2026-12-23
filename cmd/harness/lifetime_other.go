//go:build !windows

package main

func watchSessionEnd(string, func(string), func()) {}

func verifiedExistingInstance(string, string, bool) (int, bool) { return 0, false }
