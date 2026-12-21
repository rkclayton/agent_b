//go:build !windows && !linux

package phoneaccess

import (
	"os"
	"path/filepath"
)

func phoneDirectoryPath(dir *os.File, path string) (string, error) {
	return filepath.EvalSymlinks(path)
}

func CreateStage(root *os.Root, _ *os.File, staging string) (*os.File, error) {
	return root.OpenFile(staging, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

func PublishFile(_, _ *os.File, path, staging, name string) error {
	return os.Link(filepath.Join(path, staging), filepath.Join(path, name))
}
