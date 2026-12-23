//go:build !windows

package main

func watchSessionEnd(string, func(string), func()) {}

func activateExistingInstance(string, string) (int, bool) { return 0, false }

func verifiedExistingInstance(string, string, bool) (int, bool) { return 0, false }
