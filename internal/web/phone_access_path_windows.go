//go:build windows

package web

import (
	"errors"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func phoneDirectoryPath(dir *os.File, _ string) (string, error) {
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(dir.Fd()), &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if n >= uint32(len(buf)) {
			if n > 32768 {
				return "", errors.New("folder path is too long")
			}
			buf = make([]uint16, n+1)
			continue
		}
		path := windows.UTF16ToString(buf[:n])
		if strings.HasPrefix(path, `\\?\UNC\`) {
			return `\\` + strings.TrimPrefix(path, `\\?\UNC\`), nil
		}
		return strings.TrimPrefix(path, `\\?\`), nil
	}
}

func createPhoneStage(_ *os.Root, dir *os.File, staging string) (*os.File, error) {
	name, err := windows.NewNTUnicodeString(staging)
	if err != nil {
		return nil, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(dir.Fd()), ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var file windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&file, windows.FILE_GENERIC_WRITE|windows.FILE_READ_ATTRIBUTES|windows.DELETE, &attrs, &status, nil,
		windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ, windows.FILE_CREATE,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(file), staging), nil
}

func publishPhoneFile(_ *os.File, file *os.File, _, _, name string) error {
	units, err := windows.UTF16FromString(name)
	if err != nil {
		return err
	}
	// A bare relative name renames this open file in its existing directory.
	type renameInfo struct {
		replaceIfExists uint32
		rootDirectory   windows.Handle
		fileNameLength  uint32
		fileName        uint16
	}
	var layout renameInfo
	offset := int(unsafe.Offsetof(layout.fileName))
	buffer := make([]byte, offset+len(units)*2)
	info := (*renameInfo)(unsafe.Pointer(&buffer[0]))
	info.fileNameLength = uint32((len(units) - 1) * 2)
	copy(unsafe.Slice(&info.fileName, len(units)), units)
	var status windows.IO_STATUS_BLOCK
	err = windows.NtSetInformationFile(windows.Handle(file.Fd()), &status, &buffer[0], uint32(len(buffer)), windows.FileRenameInformation)
	if code, ok := err.(windows.NTStatus); ok {
		return code.Errno()
	}
	return err
}
