//go:build linux || darwin

package credential

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"syscall"
)

func pairingStore(root, name string) (*Store, error) {
	dir := filepath.Join(root, "pairing")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := tightenPairingMode(dir, 0700, true); err != nil {
		return nil, err
	}
	return &Store{path: filepath.Join(dir, name+".key"), tempPrefix: ".pairing-*", localKey: true}, nil
}

func tightenPairingMode(path string, mode os.FileMode, directory bool) error {
	file, err := openPairingPath(path, directory)
	if err != nil {
		return err
	}
	defer file.Close()
	return tightenPairingFile(file, mode, directory)
}

func openPairingPath(path string, directory bool) (*os.File, error) {
	flags := os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if directory {
		flags |= syscall.O_DIRECTORY
	}
	return os.OpenFile(path, flags, 0)
}

func tightenPairingFile(file *os.File, mode os.FileMode, directory bool) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if (directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) {
		return errors.New("private credential storage has an unexpected file type")
	}
	if info.Mode().Perm() != mode {
		if err := file.Chmod(mode); err != nil {
			return fmt.Errorf("tighten private credential permissions: %w", err)
		}
		verified, err := file.Stat()
		if err != nil {
			return err
		}
		if verified.Mode().Perm() != mode {
			return errors.New("filesystem did not enforce private credential permissions")
		}
		log.Print("tightened private credential storage permissions")
	}
	return nil
}

func readPairingKey(path string) ([]byte, error) {
	file, err := openPairingPath(path, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotStored
		}
		return nil, err
	}
	defer file.Close()
	if err := tightenPairingFile(file, 0600, false); err != nil {
		return nil, err
	}
	const limit = 32 << 10
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if len(data) > limit {
		return nil, errors.New("stored pairing key exceeds 32 KiB")
	}
	return data, err
}

const privateCredentialFiles = true

func readPrivateCredential(path string) ([]byte, error) {
	if err := tightenPairingMode(filepath.Dir(path), 0700, true); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotStored
		}
		return nil, err
	}
	file, err := openPairingPath(path, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotStored
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := tightenPairingFile(file, 0600, false); err != nil {
		return nil, err
	}
	return io.ReadAll(file)
}
