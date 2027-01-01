//go:build linux || darwin

package main

import (
	"harness/internal/hostplatform"
	"os"
	"path/filepath"
	"syscall"
)

func lockRunMarker(path string) (func(), error) {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		dir.Close()
		return nil, err
	}
	return func() { dir.Close() }, nil
}

func processCreated(pid int) int64               { return hostplatform.ProcessCreated(pid) }
func processRunning(pid int, created int64) bool { return hostplatform.ProcessRunning(pid, created) }
