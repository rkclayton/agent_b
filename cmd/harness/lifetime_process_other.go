//go:build !windows && !linux

package main

func processCreated(int) int64       { return 0 }
func processRunning(int, int64) bool { return false }
