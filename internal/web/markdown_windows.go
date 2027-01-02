package web

import (
	"fmt"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

var executeMarkdown = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteW")

func init() {
	openMarkdown = func(path string) error {
		target, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return err
		}
		verb, _ := windows.UTF16PtrFromString("open")
		result, _, _ := executeMarkdown.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, 1)
		if result > 32 {
			return nil
		}
		if result != 31 {
			return fmt.Errorf("ShellExecuteW status %d", result)
		}
		// SE_ERR_NOASSOC. Use the system copy even when the workspace contains a namesake.
		dir, err := windows.GetSystemDirectory()
		if err != nil {
			return err
		}
		cmd := exec.Command(dir+"\\notepad.exe", path)
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	}
}
