package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"harness/internal/updater"
)

var shellExecuteURL = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteW")

func init() {
	hostWindowBrowser = func(address string) error {
		if !startsHelpers || os.Getenv("AGENTB_TEST_HOST_WINDOW_FAILURE") != "" || os.Getenv("AGENTB_NO_BROWSER") != "" {
			return fmt.Errorf("external browser disabled for this launch")
		}
		return launchDefaultBrowser(0, address)
	}
}

func launchDefaultBrowser(window uintptr, address string) error {
	target, err := syscall.UTF16PtrFromString(address)
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("open")
	result, _, _ := shellExecuteURL.Call(window, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, 1)
	if result <= 32 {
		return fmt.Errorf("ShellExecuteW status %d", result)
	}
	return nil
}

func webViewString(object unsafe.Pointer, method int) string {
	var value *uint16
	if comCall(object, method, uintptr(unsafe.Pointer(&value))) != 0 || value == nil {
		return ""
	}
	defer coTaskMemFree(uintptr(unsafe.Pointer(value)))
	return utf16PtrToString(value)
}

func sameWindowOrigin(origin, target *url.URL) bool {
	return target.Scheme == origin.Scheme && strings.EqualFold(target.Host, origin.Host) && target.User == nil
}

// The event is suppressed before handing the exact URI to the operating system.
// Internal pages keep the native WebView2 popup behavior.
func routeWindowPopup(origin *url.URL, source, address string, dismiss func() uintptr, open func(string) error) (uintptr, error) {
	target, targetErr := url.Parse(address)
	page, pageErr := url.Parse(source)
	if targetErr != nil || pageErr != nil || !sameWindowOrigin(origin, page) ||
		(target.Scheme != "https" && target.Scheme != "http") || target.Hostname() == "" || target.User != nil {
		return dismiss(), nil
	}
	if sameWindowOrigin(origin, target) {
		if target.Path != "/api/release-history" {
			return 0, nil
		}
		address = updater.ReleaseHistoryURL()
	}
	if status := dismiss(); status != 0 {
		return status, nil
	}
	return 0, open(address)
}

func (w *hostWindow) installBrowserOpener() error {
	origin, err := url.Parse(w.url)
	if err != nil {
		return err
	}
	w.newWindowRequested = newCOMHandler(func(_ uintptr, args unsafe.Pointer) uintptr {
		address := webViewString(args, 3) // get_Uri
		result, openErr := routeWindowPopup(origin, webViewString(w.webview, 4), address, func() uintptr {
			return comCall(args, 6, 1) // put_Handled(TRUE)
		}, func(target string) error {
			if err := launchDefaultBrowser(w.hwnd, target); err != nil {
				return err
			}
			if target != address {
				payload, _ := syscall.UTF16PtrFromString(`{"releaseHistoryOpened":true}`)
				comCall(w.webview, 32, uintptr(unsafe.Pointer(payload)))
			}
			return nil
		})
		if openErr != nil {
			log.Printf("Default browser open: %v", openErr)
			message, _ := json.Marshal(map[string]string{"desktopBrowserFailed": address})
			payload, _ := syscall.UTF16PtrFromString(string(message))
			comCall(w.webview, 32, uintptr(unsafe.Pointer(payload))) // PostWebMessageAsJson
		}
		return result
	})
	if status := comCall(w.webview, 44, w.newWindowRequested.pointer(), uintptr(unsafe.Pointer(&w.newWindowToken))); status != 0 {
		w.newWindowRequested = nil
		return fmt.Errorf("add_NewWindowRequested failed (0x%X)", uint32(status))
	}
	return nil
}
