//go:build darwin

package hostplatform

import (
	"context"
	"encoding/binary"
	"runtime"
	"strings"
	"syscall"
)

// ReadSpecs leaves the video memory out: an Apple GPU shares the machine's.
func ReadSpecs(context.Context) Specs {
	var specs Specs
	specs.CPUName, _ = syscall.Sysctl("machdep.cpu.brand_string")
	if version, err := syscall.Sysctl("kern.osproductversion"); err == nil {
		specs.OS = strings.TrimSpace("macos " + numericVersion(version))
	}
	// Sysctl drops one trailing zero byte of the 8-byte number
	if raw, err := syscall.Sysctl("hw.memsize"); err == nil {
		var number [8]byte
		copy(number[:], raw)
		specs.Memory = int64(binary.LittleEndian.Uint64(number[:]))
	}
	if runtime.GOARCH == "arm64" {
		specs.GPUVendor = "apple"
	}
	return specs
}
