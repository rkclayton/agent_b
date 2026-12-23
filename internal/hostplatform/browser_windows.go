package hostplatform

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

func FindBrowser() (string, error) {
	for _, candidate := range []string{filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"), filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"), "msedge.exe"} {
		if resolved, err := exec.LookPath(candidate); err == nil {
			return resolved, nil
		}
	}
	return "", errors.New("Microsoft Edge is not installed")
}
