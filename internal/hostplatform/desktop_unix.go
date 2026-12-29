//go:build cgo && ((linux && linuxdesktop) || (darwin && macdesktop))

package hostplatform

/*
#cgo linux LDFLAGS: -ldl -pthread
#cgo darwin CFLAGS: -fobjc-arc
#cgo darwin LDFLAGS: -framework Cocoa -framework WebKit -framework UserNotifications
#include <stdlib.h>
#include "desktop_unix.h"
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"
)

const NativeWindow = true

var nativeCloseGuard struct {
	sync.RWMutex
	allow func() bool
}

var closePending atomic.Bool

//export agentbWindowCloseRequested
func agentbWindowCloseRequested() {
	if !closePending.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer closePending.Store(false)
		nativeCloseGuard.RLock()
		guard := nativeCloseGuard.allow
		nativeCloseGuard.RUnlock()
		if guard == nil || guard() {
			NativeWindowAction("close-now", "")
		} else {
			NativeWindowAction("raise", "")
		}
	}()
}

//export agentbBrowserFailureScript
func agentbBrowserFailureScript(address *C.char) *C.char {
	value, _ := json.Marshal(C.GoString(address))
	return C.CString("dispatchEvent(new CustomEvent('desktop-browser-failed', {detail: " + string(value) + "}));")
}

func NativeWindowAvailable() (string, error) {
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return "", errors.New("no desktop display is available")
	}
	var major, minor, micro C.uint
	if C.agentb_webkit_available(&major, &minor, &micro) == 0 {
		return "", errors.New("the system web view runtime is unavailable")
	}
	return fmt.Sprintf("%d.%d.%d", major, minor, micro), nil
}

func RunNativeWindow(address, dataDir, title string, allowClose func() bool) error {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	nativeCloseGuard.Lock()
	nativeCloseGuard.allow = allowClose
	nativeCloseGuard.Unlock()
	defer func() { nativeCloseGuard.Lock(); nativeCloseGuard.allow = nil; nativeCloseGuard.Unlock() }()
	url, data, name := C.CString(address), C.CString(dataDir), C.CString(title)
	defer C.free(unsafe.Pointer(url))
	defer C.free(unsafe.Pointer(data))
	defer C.free(unsafe.Pointer(name))
	sizePath := filepath.Join(dataDir, "window-size.json")
	size := struct{ Width, Height int }{1280, 860}
	if raw, err := os.ReadFile(sizePath); err == nil {
		var stored struct{ Width, Height int }
		if json.Unmarshal(raw, &stored) == nil && stored.Width >= 304 && stored.Height >= 254 {
			size = stored
		}
	}
	width, height := C.int(size.Width), C.int(size.Height)
	switch C.agentb_webkit_run(url, data, name, &width, &height) {
	case 0:
		size.Width, size.Height = int(width), int(height)
		if err := saveDesktopSize(sizePath, size); err != nil {
			log.Print("desktop window size could not be saved")
		}
		return nil
	case 1:
		return errors.New("the system web view runtime is unavailable")
	case 2:
		return errors.New("could not connect to the desktop display")
	default:
		return errors.New("the system web view could not create the window")
	}
}

func NativeWindowAction(action, title string) bool {
	actions := map[string]C.int{"minimize": 1, "maximize": 2, "close": 3, "close-now": 4, "title": 5, "raise": 6}
	kind, ok := actions[action]
	if !ok {
		return false
	}
	name := C.CString(title)
	defer C.free(unsafe.Pointer(name))
	return C.agentb_webkit_action(kind, name) != 0
}

func NativeWindowVisible() bool { return C.agentb_webkit_visible() != 0 }

func NativeWindowActive() bool { return C.agentb_webkit_active() != 0 }

func saveDesktopSize(path string, size any) error {
	payload, err := json.Marshal(size)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".window-size-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(payload)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return AtomicReplace(file.Name(), path)
}
