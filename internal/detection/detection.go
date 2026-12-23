package detection

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"

	"harness/internal/quietproc"
)

func windowsPowerShell() string {
	return filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
}

func Local(ctx context.Context, scriptPath string) (any, error) {
	switch runtime.GOOS {
	case "windows":
	case "linux":
		meminfo, _ := os.ReadFile("/proc/meminfo")
		return linuxFacts(ctx, string(meminfo), "/sys/class/drm", os.ReadFile), nil
	case "darwin":
		size, _ := quietOutput(ctx, "/usr/sbin/sysctl", "-n", "hw.memsize")
		chip, _ := quietOutput(ctx, "/usr/sbin/sysctl", "-n", "machdep.cpu.brand_string")
		memory, _ := strconv.ParseInt(size, 10, 64)
		return unixFacts(memory, []map[string]any{{"vendor": "Apple", "name": chip, "unified_memory_bytes": memory}}, false, false), nil
	default:
		return map[string]any{"supported": false, "reason": "local detection is unavailable on this system"}, nil
	}
	command := exec.CommandContext(ctx, windowsPowerShell(), "-NoLogo", "-NoProfile", "-NonInteractive", "-File", scriptPath)
	quietproc.Quiet(command)
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("local detection failed: %w", err)
	}
	var report any
	if err := json.Unmarshal(output, &report); err != nil {
		return nil, fmt.Errorf("decode local detection report: %w", err)
	}
	return report, nil
}

func memoryLeft(ctx context.Context, scriptPath string, port int) (int64, error) {
	switch runtime.GOOS {
	case "windows":
		return windowsMemoryLeft(ctx, scriptPath, port)
	case "linux":
		meminfo, _ := os.ReadFile("/proc/meminfo")
		return linuxMemoryLeft(ctx, string(meminfo), port)
	case "darwin":
		report, _ := quietOutput(ctx, "/usr/bin/vm_stat")
		return macMemoryLeft(report)
	}
	return -1, ErrMemoryUnknown
}
