package detection

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"harness/internal/hostplatform"
	"harness/internal/quietproc"
)

func Local(ctx context.Context, scriptPath string) (any, error) {
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		specs := hostplatform.ReadSpecs(ctx)
		hardware := specs.CPUName
		if hardware == "" {
			hardware = specs.OS + " · " + runtime.GOARCH
		}
		return map[string]any{"supported": true, "system_memory_bytes": specs.Memory, "hardware": hardware, "gpus": []any{}, "accelerators": map[string]bool{"cuda": false, "vulkan": false}}, nil
	}
	if runtime.GOOS != "windows" {
		return map[string]any{"supported": false, "reason": "local detection is available on Windows"}, nil
	}
	powershell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	command := exec.CommandContext(ctx, powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-File", scriptPath)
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
