package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"
)

func TestFramePrintRoute(t *testing.T) {
	origin, _ := url.Parse("http://127.0.0.1:12345/chat")
	for _, address := range []string{"http://127.0.0.1:12346/api/visualization-frame", "http://127.0.0.1:12345/api/state", "https://example.test/api/visualization-frame", "http://127.0.0.1:12345/api/%76isualization-frame"} {
		if framePrintURL(origin, address) {
			t.Fatal(address)
		}
	}
	if !framePrintURL(origin, "http://127.0.0.1:12345/api/visualization-frame?session=one&entry_key=tool%3Aone") {
		t.Fatal("frame route refused")
	}
}

func TestHiddenFramePDF(t *testing.T) {
	if _, err := hostWindowAvailable(); err != nil {
		t.Skip(err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer discardThreadQuitMessages()
	procCoInitializeEx.Call(0, 2)
	defer procCoUninitialize.Call()
	root := t.TempDir()
	w := &hostWindow{userDataDir: filepath.Join(root, "view"), ready: make(chan error, 1)}
	defer w.dispose()
	if err := w.createWindow("PDF fixture", false); err != nil {
		t.Fatal(err)
	}
	hwnd := w.hwnd
	data := make(chan []byte, 1)
	body := []byte("<h1>Frame PDF</h1>")
	dir := os.Getenv("AGENTB_TEST_PRINT_FIXTURE")
	if dir != "" {
		var err error
		body, err = os.ReadFile(filepath.Join(dir, "sealed.html"))
		if err != nil {
			t.Fatal(err)
		}
	}
	const signal = 0x8644
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat":
			out.Header().Set("Content-Type", "text/html")
			fmt.Fprint(out, `<script>
 chrome.webview.addEventListener('message',e=>fetch('/done',{method:'POST',body:e.data.data?Uint8Array.from(atob(e.data.data),c=>c.charCodeAt(0)):''}));
 chrome.webview.postMessage('answer.frame '+location.origin+'/api/visualization-frame?session=one');
 </script>`)
		case "/api/visualization-frame":
			out.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; font-src data:; img-src data:; connect-src 'none'")
			out.Header().Set("Content-Type", "text/html")
			out.Write(body)
		case "/done":
			pdf, _ := io.ReadAll(io.LimitReader(r.Body, 16<<20))
			data <- pdf
			procPostMessage.Call(hwnd, signal, 1, 0)
		}
	}))
	defer server.Close()
	w.url = server.URL + "/chat"
	if err := w.startWebView(); err != nil {
		t.Fatal(err)
	}
	timer := time.AfterFunc(20*time.Second, func() { procPostMessage.Call(hwnd, signal, 0, 0) })
	defer timer.Stop()
	for {
		var msg windowMessage
		result, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(result) <= 0 {
			t.Fatal("pump ended")
		}
		if msg.message == signal {
			if msg.wParam == 0 {
				t.Fatal("print timed out")
			}
			pdf := <-data
			if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
				t.Fatal("missing PDF")
			}
			if dir != "" {
				if err := os.WriteFile(filepath.Join(dir, "native.pdf"), pdf, 0600); err != nil {
					t.Fatal(err)
				}
			}
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}
