package updater

import (
	"runtime"

	"golang.org/x/sys/windows"
)

const imageFileMachineARM64 = 0xAA64

// armMachine reports whether the PC's own processor is ARM64. An emulated x64
// process is told GOARCH amd64, so Windows is asked for the native machine.
func armMachine() bool {
	if runtime.GOARCH == "arm64" {
		return true
	}
	var emulated, native uint16
	err := windows.IsWow64Process2(windows.CurrentProcess(), &emulated, &native)
	return err == nil && native == imageFileMachineARM64
}
