//go:build linux || darwin

package main

import "harness/internal/hostplatform"

func processCreated(pid int) int64               { return hostplatform.ProcessCreated(pid) }
func processRunning(pid int, created int64) bool { return hostplatform.ProcessRunning(pid, created) }
