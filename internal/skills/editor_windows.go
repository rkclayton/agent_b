//go:build windows

package skills

import (
	"os"
	"syscall"
)

func singleLink(f *os.File, info os.FileInfo) bool {
	var data syscall.ByHandleFileInformation
	return syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &data) == nil && data.NumberOfLinks == 1
}
