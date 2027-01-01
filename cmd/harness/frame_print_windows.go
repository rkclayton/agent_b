package main

import (
	"log"
	"net/url"
	"regexp"
	"runtime"
	"syscall"
	"unsafe"
)

// Close only after WebView2 returns from its completion callback.
const wmClosePrinter = 0x8008

// Print a second, top-level copy of the same sandboxed document. Never
// transfer HTML into the application origin or change the frame's CSP.
type framePrinter struct {
	environment, controller, view    unsafe.Pointer
	created, starting, loaded, popup *comHandler
	address                          string
}

var printRoute = regexp.MustCompile("^/api/(broker/desktop/window/[a-f0-9]{32}/api/)?visualization-frame$")

func framePrintURL(origin *url.URL, address string) bool {
	u, err := url.Parse(address)
	return err == nil && sameWindowOrigin(origin, u) && u.RawPath == "" && printRoute.MatchString(u.Path) && u.Fragment == ""
}

func (p *framePrinter) close() {
	if p.controller != nil {
		comCall(p.controller, 24)
		comRelease(p.controller)
		p.controller = nil
	}
	if p.view != nil {
		comRelease(p.view)
		p.view = nil
	}
	p.address = ""
}

func (w *hostWindow) printDocument(view unsafe.Pointer, finish func(uintptr, unsafe.Pointer) uintptr) {
	method, _ := syscall.UTF16PtrFromString("Page.printToPDF")
	options, _ := syscall.UTF16PtrFromString(`{"printBackground":true,"preferCSSPageSize":true}`)
	if hr := comCall(view, 36, uintptr(unsafe.Pointer(method)), uintptr(unsafe.Pointer(options)), w.printDone.pointer()); int32(hr) < 0 {
		finish(hr, nil)
	}
	runtime.KeepAlive(method)
	runtime.KeepAlive(options)
}

func (w *hostWindow) printFrame(address string, finish func(uintptr, unsafe.Pointer) uintptr) {
	p := &w.printer
	fail := func(step string, hr uintptr) uintptr {
		log.Printf("Frame PDF step=%s result=0x%X", step, uint32(hr))
		return finish(hr, nil)
	}
	if p.created == nil {
		p.starting = newCOMHandler(func(_ uintptr, args unsafe.Pointer) uintptr {
			if webViewString(args, 3) != p.address {
				return comCall(args, 8, 1)
			}
			return 0
		})
		p.popup = newCOMHandler(func(_ uintptr, args unsafe.Pointer) uintptr { return comCall(args, 6, 1) })
		p.loaded = newCOMHandler(func(_ uintptr, args unsafe.Pointer) uintptr {
			if p.view == nil {
				return 0
			}
			var ok int32
			if hr := comCall(args, 3, uintptr(unsafe.Pointer(&ok))); hr != 0 || ok == 0 || webViewString(p.view, 4) != p.address {
				return fail("navigation", hr)
			}
			w.printDocument(p.view, finish)
			return 0
		})
		p.created = newCOMHandler(func(hr uintptr, controller unsafe.Pointer) uintptr {
			if w.webview == nil {
				return 0
			}
			if hr != 0 || controller == nil {
				return fail("controller", hr)
			}
			comCall(controller, 1)
			p.controller = controller
			comCall(controller, 4, 0) // put_IsVisible(FALSE)
			bounds := rect{0, 0, 800, 1056}
			comCall(controller, 6, uintptr(unsafe.Pointer(&bounds)))
			var view unsafe.Pointer
			if hr = comCall(controller, 25, uintptr(unsafe.Pointer(&view))); hr != 0 || view == nil {
				return fail("view", hr)
			}
			p.view = view
			var token int64
			for _, event := range []struct {
				index   int
				handler *comHandler
			}{{7, p.starting}, {15, p.loaded}, {44, p.popup}} {
				if hr = comCall(view, event.index, event.handler.pointer(), uintptr(unsafe.Pointer(&token))); hr != 0 {
					return fail("handler", hr)
				}
			}
			target, _ := syscall.UTF16PtrFromString(p.address)
			hr = comCall(view, 5, uintptr(unsafe.Pointer(target)))
			runtime.KeepAlive(target)
			if hr != 0 {
				return fail("navigate", hr)
			}
			return 0
		})
	}
	p.address = address
	if hr := createHostController(p.environment, w.hwnd, p.created); hr != 0 {
		fail("create", hr)
	}
}
