package config

import (
	"os"
	"path/filepath"
)

// WriteSettingsFile replaces a profile or machine settings file only after the
// complete new document reaches disk. Interrupted migrations can retry from
// either complete version.
func WriteSettingsFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
