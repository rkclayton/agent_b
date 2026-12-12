package web

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func phoneDirectoryPath(dir *os.File, _ string) (string, error) {
	return os.Readlink(phoneFileDescriptor(dir))
}

func phoneFileDescriptor(file *os.File) string {
	return fmt.Sprintf("/proc/self/fd/%d", file.Fd())
}

func createPhoneStage(root *os.Root, _ *os.File, staging string) (*os.File, error) {
	return root.OpenFile(staging, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

func publishPhoneFile(dir, file *os.File, _, _, name string) error {
	return unix.Linkat(unix.AT_FDCWD, phoneFileDescriptor(file), int(dir.Fd()), name, unix.AT_SYMLINK_FOLLOW)
}
