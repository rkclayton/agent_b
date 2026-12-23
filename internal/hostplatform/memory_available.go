package hostplatform

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"

	"harness/internal/quietproc"
)

// AvailableMemory reads the operating system's currently available physical memory.
func AvailableMemory(ctx context.Context) (int64, error) {
	switch runtime.GOOS {
	case "linux":
		body, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0, err
		}
		for _, line := range strings.Split(string(body), "\n") {
			var kb int64
			if _, err := fmt.Sscanf(line, "MemAvailable: %d kB", &kb); err == nil {
				return kb * 1024, nil
			}
		}
	case "darwin":
		body, err := quietproc.Quiet(exec.CommandContext(ctx, "/usr/bin/vm_stat")).Output()
		if err != nil {
			return 0, err
		}
		var pageSize, pages int64
		for _, line := range strings.Split(string(body), "\n") {
			if _, err := fmt.Sscanf(line, "Mach Virtual Memory Statistics: (page size of %d bytes)", &pageSize); err == nil {
				continue
			}
			key, value, ok := strings.Cut(line, ":")
			if ok && (key == "Pages free" || key == "Pages inactive" || key == "Pages speculative") {
				count, err := strconv.ParseInt(strings.TrimRight(strings.TrimSpace(value), "."), 10, 64)
				if err != nil {
					return 0, err
				}
				pages += count
			}
		}
		if pageSize > 0 {
			return pages * pageSize, nil
		}
	case "windows":
		body, err := quietproc.Quiet(exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", "(Get-CimInstance Win32_OperatingSystem).FreePhysicalMemory")).Output()
		if err != nil {
			return 0, err
		}
		kb, err := strconv.ParseInt(strings.TrimSpace(string(body)), 10, 64)
		return kb * 1024, err
	}
	return 0, fmt.Errorf("available memory is unavailable")
}
