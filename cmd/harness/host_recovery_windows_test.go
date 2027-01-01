package main

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// Run the compiled test beside the pinned loader. The HWND is never shown.
func TestHiddenRendererRecovery(t *testing.T) {
	if _, err := hostWindowAvailable(); err != nil {
		t.Skip(err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer discardThreadQuitMessages()
	procCoInitializeEx.Call(0, 2)
	defer procCoUninitialize.Call()
	var lines bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(io.MultiWriter(log.Writer(), &lines))
	const signal = 0x8643
	var hwnd uintptr
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {

			out.Header().Set("Content-Type", "text/html")
			fmt.Fprint(out, `<textarea></textarea><script>
 let n=Number(sessionStorage.turn||0);sessionStorage.turn=n+1;
 if(!n)sessionStorage.text='unsent';
 document.querySelector('textarea').value=sessionStorage.text;
 setTimeout(()=>{if(document.querySelector('textarea').value==='unsent')fetch('/ready'+n);
 if(!n)while(true){}},500)
 </script>`)
		} else if strings.HasPrefix(r.URL.Path, "/ready") {
			procPostMessage.Call(hwnd, signal, uintptr(r.URL.Path[6]-'0'), 0)
		}
	}))
	root := t.TempDir()
	w := &hostWindow{userDataDir: filepath.Join(root, "view"), ready: make(chan error, 1)}
	defer w.dispose()
	if err := w.createWindow("Recovery fixture", false); err != nil {
		t.Fatal(err)
	}
	hwnd = w.hwnd
	server.Start()
	defer server.Close()
	w.url = server.URL
	t.Setenv("AGENTB_WEBVIEW2_DEBUG_PORT", "")
	if err := w.startWebView(); err != nil {
		t.Fatal(err)
	}
	timer := time.AfterFunc(45*time.Second, func() { procPostMessage.Call(hwnd, signal, 99, 0) })
	defer timer.Stop()
	var started time.Time
	done := newCOMHandler(func(uintptr, unsafe.Pointer) uintptr { return 0 })
	for {
		var msg windowMessage
		result, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(result) <= 0 {
			select {
			case err := <-w.ready:
				t.Fatalf("pump ended: %v", err)
			default:
				t.Fatal("pump ended early")
			}
		}
		if msg.message != signal {
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
			continue
		}
		elapsed := time.Since(started)
		if msg.wParam != 0 {
			t.Log(msg.wParam, elapsed)
		}
		switch msg.wParam {
		case 0:
			started = time.Now()
		case 1:
			if elapsed > 40*time.Second || !strings.Contains(lines.String(), "window.reload kind=timeout") {
				t.Fatal(lines.String())
			}
			method, _ := syscall.UTF16PtrFromString("Page.crash")
			params, _ := syscall.UTF16PtrFromString("{}")
			started = time.Now()
			if code := comCall(w.webview, 36, uintptr(unsafe.Pointer(method)), uintptr(unsafe.Pointer(params)), done.pointer()); code != 0 {
				t.Fatalf("Page.crash: %x", code)
			}
		case 2:
			if elapsed > 40*time.Second || !strings.Contains(lines.String(), "window.reload kind=renderer") {
				t.Fatal(lines.String())
			}
			runtime.KeepAlive(done)
			return
		default:
			t.Fatalf("recovery failed: %s", lines.String())
		}
	}
}
