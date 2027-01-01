//go:build windows

package phoneaccess

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func driveRoots() ([]string, error) {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil, err
	}
	roots := []string{}
	for i := 0; i < 26; i++ {
		if mask&(1<<i) != 0 {
			roots = append(roots, string(rune('A'+i))+":\\")
		}
	}
	return roots, nil
}

func CreateStage(_ *os.Root, dir *os.File, staging string) (*os.File, error) {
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
		if code, ok := err.(windows.NTStatus); ok {
			return nil, code.Errno()
		}
		return nil, err
	}
	return os.NewFile(uintptr(file), staging), nil
}

func PublishFile(_ *os.File, file *os.File, _, _, name string) error {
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
