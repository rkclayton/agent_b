package main

import (
	"log"
	"os"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

const (
	hostWatchTimer    = 0x5732
	wmRecoverRenderer = 0x8007
)

type pageWatch struct {
	failed, reply, interrupted *comHandler
	token                      int64
	deadline                   time.Time
	missed                     int
	last                       time.Time
	rendererExited             bool
}

// All callbacks and the timer run on the window's STA. Reuse the same
// handlers for the entire window: syscall.NewCallback cannot be freed.
func (w *hostWindow) startWatch() {
	a := &w.watch
	a.last = time.Now()
	a.failed = newCOMHandler(func(_ uintptr, args unsafe.Pointer) uintptr {
		var kind uint32
		if args != nil && comCall(args, 3, uintptr(unsafe.Pointer(&kind))) == 0 && kind == 1 && !a.rendererExited {
			a.rendererExited = true
			procPostMessage.Call(w.hwnd, wmRecoverRenderer, 0, 0)
		}
		return 0
	})
	if code := comCall(w.webview, 25, a.failed.pointer(), uintptr(unsafe.Pointer(&a.token))); code != 0 {
		log.Printf("WebView2 add_ProcessFailed failed (0x%X)", uint32(code))
		a.failed = nil
	}
	a.reply = newCOMHandler(func(code uintptr, _ unsafe.Pointer) uintptr {
		if code == 0 {
			a.missed = 0
			a.last = time.Now()
		}
		return 0
	})
	a.interrupted = newCOMHandler(func(code uintptr, _ unsafe.Pointer) uintptr {

		if code != 0 {
			log.Printf("WebView2 recovery protocol failed (0x%X)", uint32(code))
		}
		return 0
	})
	if id, _, err := user32.NewProc("SetTimer").Call(w.hwnd, hostWatchTimer, 1000, 0); id == 0 {
		log.Printf("WebView2 page timer: %v", err)
	}
	// Establish the protocol session while the renderer can still answer.
	// A first connection during a runaway script waits behind that script.
	method, _ := syscall.UTF16PtrFromString("Runtime.getIsolateId")
	params, _ := syscall.UTF16PtrFromString("{}")
	if hr := comCall(w.webview, 36, uintptr(unsafe.Pointer(method)), uintptr(unsafe.Pointer(params)), a.interrupted.pointer()); hr != 0 {
		log.Printf("WebView2 recovery protocol setup failed (0x%X)", uint32(hr))
	}
	w.probePage()
}

func (w *hostWindow) stopWatch() {
	if w.watch.reply == nil {
		return
	}
	user32.NewProc("KillTimer").Call(w.hwnd, hostWatchTimer)
	if w.watch.failed != nil {
		comCall(w.webview, 26, uintptr(w.watch.token))
	}
}

func (w *hostWindow) probePage() {
	a := &w.watch
	if w.webview == nil || a.reply == nil || a.rendererExited {
		return
	}
	if time.Until(a.deadline) > 50*time.Millisecond {
		return
	}
	if a.missed >= 3 {
		w.reloadPage("timeout")
		return
	}
	// Allow two seconds for the third reply before interrupting the page.
	a.missed++
	a.deadline = time.Now().Add(10 * time.Second)
	if a.missed == 3 {
		a.deadline = time.Now().Add(2 * time.Second)
	}
	// A navigation replaces the root element while the frame can remain hidden.
	script := ""
	if w.motionHidden {
		script = hideAnimationScript
	}
	probe, _ := syscall.UTF16PtrFromString(script)
	if code := comCall(w.webview, 29, uintptr(unsafe.Pointer(probe)), a.reply.pointer()); code != 0 {
		log.Printf("WebView2 ExecuteScript failed (0x%X)", uint32(code))
	}
}

func (w *hostWindow) reloadPage(kind string) {
	a := &w.watch
	if w.webview == nil {
		return
	}
	now := time.Now()
	// A navigation can wait forever for the running script to yield.
	if kind == "timeout" {
		method, _ := syscall.UTF16PtrFromString("Runtime.terminateExecution")
		params, _ := syscall.UTF16PtrFromString("{}")
		if hr := comCall(w.webview, 36, uintptr(unsafe.Pointer(method)), uintptr(unsafe.Pointer(params)), a.interrupted.pointer()); hr != 0 {
			log.Printf("WebView2 interrupt request failed (0x%X)", uint32(hr))
		}
	}

	code := comCall(w.webview, 31)
	log.Printf("window.reload kind=%s elapsed_ms=%d result=0x%X", kind, now.Sub(a.last).Milliseconds(), uint32(code))
	a.last = now
	a.deadline = time.Time{}
	a.missed = 0
	a.rendererExited = false
}

// WebView2 reads this at environment creation. Leave inherited options intact.
func hostDebugArguments() func() {
	const key = "WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"
	raw := os.Getenv("AGENTB_WEBVIEW2_DEBUG_PORT")
	if raw == "" {
		return func() {}
	}
	port, err := strconv.ParseUint(raw, 10, 16)
	if err != nil || port == 0 {
		log.Print("Invalid WebView2 debug port")
		return func() {}
	}
	old, exists := os.LookupEnv(key)
	if err := os.Setenv(key, old+" --remote-debugging-address=127.0.0.1 --remote-debugging-port="+strconv.Itoa(int(port))); err != nil {
		log.Printf("WebView2 debug arguments: %v", err)
	}
	return func() {
		var err error
		if exists {
			err = os.Setenv(key, old)
		} else {
			err = os.Unsetenv(key)
		}
		if err != nil {
			log.Printf("WebView2 debug arguments restore: %v", err)
		}
	}
}
