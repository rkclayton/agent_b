package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// Withhold styles while growing the hidden client area, so the uncovered
// surface can be inspected independently of compositor timing.
func TestUnpaintedResizeBackground(t *testing.T) {
	if _, err := hostWindowAvailable(); err != nil {
		t.Skip(err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer discardThreadQuitMessages()
	procCoInitializeEx.Call(0, 2)
	defer procCoUninitialize.Call()
	root := t.TempDir()
	output := os.Getenv("AGENTB_RESIZE_SAMPLE")
	if output == "" {
		output = root
	}
	index, err := os.ReadFile(filepath.Join("..", "..", "web", "index.html"))
	if err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			out.Header().Set("Content-Type", "text/html")
			out.Write(index)
			return
		}
		out.WriteHeader(204)
	}))
	defer server.Close()

	w := &hostWindow{url: server.URL, userDataDir: filepath.Join(root, "view"), ready: make(chan error, 1)}
	defer w.dispose()
	if err := w.createWindow("Resize fixture", false); err != nil {
		t.Fatal(err)
	}
	if err := w.startWebView(); err != nil {
		t.Fatal(err)
	}
	hwnd := w.hwnd
	const step = 0x8651
	tick := func() { procPostMessage.Call(hwnd, step, 0, 0) }
	timer := time.AfterFunc(2*time.Second, tick)
	defer timer.Stop()
	timeout := time.AfterFunc(16*time.Second, func() { procPostMessage.Call(hwnd, step, 1, 0) })
	defer timeout.Stop()
	var stream unsafe.Pointer
	var result uintptr
	capture := newCOMHandler(func(hr uintptr, _ unsafe.Pointer) uintptr { result = hr; tick(); return 0 })
	defer runtime.KeepAlive(capture)
	for i := 0; ; {
		var msg windowMessage
		n, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(n) <= 0 {
			t.Fatal("pump ended")
		}
		if msg.message != step {
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
			continue
		}
		if msg.wParam != 0 || w.controller == nil {
			t.Fatal("resize fixture timed out")
		}
		if stream != nil {
			comRelease(stream)
			stream = nil
		}
		if result != 0 {
			t.Fatalf("capture %x", result)
		}
		if i == 4 {
			break
		}
		procSetWindowPosDPI.Call(hwnd, 0, 0, 0, uintptr(700+i*140), 560, 0x16)
		comCall(w.controller, 4, 1)
		file, _ := syscall.UTF16PtrFromString(filepath.Join(output, fmt.Sprintf("drag-%d.png", i)))
		hr, _, _ := syscall.NewLazyDLL("shlwapi.dll").NewProc("SHCreateStreamOnFileW").Call(uintptr(unsafe.Pointer(file)), 0x1001, uintptr(unsafe.Pointer(&stream)))
		if hr != 0 {
			t.Fatalf("stream %x", hr)
		}
		if hr = comCall(w.webview, 30, 0, uintptr(stream), capture.pointer()); hr != 0 {
			t.Fatalf("request %x", hr)
		}
		i++
	}
	var controller2 unsafe.Pointer
	iid := guid{0xC979903E, 0xD4CA, 0x4228, [8]byte{0x92, 0xEB, 0x47, 0xEE, 0x3F, 0xA9, 0x6E, 0xAB}}
	if comCall(w.controller, 0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&controller2))) != 0 || controller2 == nil {
		t.Fatal("controller2 unavailable")
	}
	defer comRelease(controller2)
	var color [4]byte
	if comCall(controller2, 26, uintptr(unsafe.Pointer(&color))) != 0 || color != [4]byte{255, 13, 16, 20} {
		t.Errorf("WebView2 ARGB=%v", color)
	}
	brush, _, _ := user32.NewProc("GetClassLongPtrW").Call(hwnd, ^uintptr(9))
	if brush == 0 {
		t.Error("missing host background brush")
	}
}
