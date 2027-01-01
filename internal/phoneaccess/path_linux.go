package phoneaccess

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func driveRoots() ([]string, error) { return []string{"/"}, nil }

func phoneFileDescriptor(file *os.File) string {
	return fmt.Sprintf("/proc/self/fd/%d", file.Fd())
}

func CreateStage(root *os.Root, _ *os.File, staging string) (*os.File, error) {
	return root.OpenFile(staging, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

func PublishFile(dir, file *os.File, _, _, name string) error {
	return unix.Linkat(unix.AT_FDCWD, phoneFileDescriptor(file), int(dir.Fd()), name, unix.AT_SYMLINK_FOLLOW)
}
