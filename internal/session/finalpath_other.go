//go:build !windows

package session

import "path/filepath"

func ExpandWindowsShortPath(path string) string { return path }

func finalPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
