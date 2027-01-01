//go:build !windows

package delivery

import (
	"crypto/rand"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

func recycle(path string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	name := filepath.Base(path) + "-" + rand.Text()
	if runtime.GOOS == "darwin" {
		return os.Rename(path, filepath.Join(home, ".Trash", name))
	}
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local", "share")
	}
	trash := filepath.Join(data, "Trash")
	for _, dir := range []string{"files", "info"} {
		if err = os.MkdirAll(filepath.Join(trash, dir), 0700); err != nil {
			return err
		}
	}
	info := filepath.Join(trash, "info", name+".trashinfo")
	escaped := (&url.URL{Path: path}).EscapedPath()
	if err = os.WriteFile(info, []byte(fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n", escaped, time.Now().Format("2006-01-02T15:04:05"))), 0600); err != nil {
		return err
	}
	if err = os.Rename(path, filepath.Join(trash, "files", name)); err != nil {
		_ = os.Remove(info)
		return err
	}
	return nil
}
