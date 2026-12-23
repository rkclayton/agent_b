//go:build !windows && !linux && !darwin

package main

func processCreated(int) int64       { return 0 }
func processRunning(int, int64) bool { return false }
