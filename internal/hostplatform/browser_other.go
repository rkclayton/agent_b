//go:build !windows && !darwin

package hostplatform

import (
	"errors"
	"os/exec"
)

func FindBrowser() (string, error) {
	for _, candidate := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "microsoft-edge", "microsoft-edge-stable"} {
		if resolved, err := exec.LookPath(candidate); err == nil {
			return resolved, nil
		}
	}
	return "", errors.New("Install a Chromium-family browser on this host")
}
