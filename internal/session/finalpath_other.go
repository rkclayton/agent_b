//go:build !windows

package session

import "path/filepath"

// NetworkPath reports Windows network path syntax. On Unix the mount path
// alone cannot distinguish a local volume from a network filesystem.
func NetworkPath(path string) bool { return false }

func ExpandWindowsShortPath(path string) string { return path }

func finalPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
