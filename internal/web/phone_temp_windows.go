package web

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"syscall"
)

// Let the OS reclaim a private spool even if the application exits during transfer.
func temporaryPhoneFile() (*os.File, error) {
	name := filepath.Join(os.TempDir(), "agentb-transfer-"+rand.Text())
	path, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	const temporaryAttribute = 0x100
	const deleteOnClose = 0x04000000
	h, err := syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.CREATE_NEW, temporaryAttribute|deleteOnClose, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), name), nil
}
