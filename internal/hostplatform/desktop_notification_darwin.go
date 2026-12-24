//go:build darwin && cgo && macdesktop

package hostplatform

/*
#include <stdlib.h>
#include "desktop_unix.h"
*/
import "C"
import (
	"errors"
	"unsafe"
)

func ShowNativeNotification(title, body string) error {
	t, b := C.CString(title), C.CString(body)
	defer C.free(unsafe.Pointer(t))
	defer C.free(unsafe.Pointer(b))
	if C.agentb_macos_notify(t, b) == 0 {
		return errors.New("allow agent_b notifications in macOS System Settings")
	}
	return nil
}
