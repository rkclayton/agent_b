//go:build !windows

package hostplatform

import (
	"os"
	"path/filepath"
	"strings"
)

func KnownFolderPath(name string) (string, bool) {
	base, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(base, strings.Title(name)), true
}
