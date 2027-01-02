//go:build windows && (amd64 || arm64)

package hostplatform

import (
	"bytes"
	"errors"
	"log"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"harness/internal/screeninput"
)

var watchUser = windows.NewLazySystemDLL("user32.dll")
var watchGDI = windows.NewLazySystemDLL("gdi32.dll")
var watchList = watchUser.NewProc("EnumDisplayMonitors")
var watchInfo = watchUser.NewProc("GetMonitorInfoW")
var watchBlit = watchGDI.NewProc("BitBlt")
var watchFlush = watchGDI.NewProc("GdiFlush")
var watchCursor = watchUser.NewProc("GetCursorInfo")
var watchDraw = watchUser.NewProc("DrawIconEx")
var watchDesktop = watchUser.NewProc("OpenInputDesktop")
var watchObject = watchUser.NewProc("GetUserObjectInformationW")
var watchClose = watchUser.NewProc("CloseDesktop")
var watchDPI = watchUser.NewProc("SetThreadDpiAwarenessContext")

type watchRect struct{ x, y, right, bottom int32 }
type watchMonitor struct {
	size         uint32
	screen, work watchRect
	primary      uint32
}
type watchDisplays struct{ list []watchRect }

var watchMonitors = syscall.NewCallback(func(monitor, dc, rect uintptr, displays *watchDisplays) uintptr {
	info := watchMonitor{size: 40}
	if ok, _, _ := watchInfo.Call(monitor, uintptr(unsafe.Pointer(&info))); ok != 0 {
		if info.primary&1 != 0 {
			displays.list = append([]watchRect{info.screen}, displays.list...)
		} else {
			displays.list = append(displays.list, info.screen)
		}
	}
	return 1
})

func watchUnlocked() bool {
	desk, _, _ := watchDesktop.Call(0, 0, 1)
	if desk == 0 {
		return false
	}
	defer watchClose.Call(desk)
	var name [256]uint16
	var needed uint32
	ok, _, _ := watchObject.Call(desk, 2, uintptr(unsafe.Pointer(&name)), 512, uintptr(unsafe.Pointer(&needed)))
	return ok != 0 && windows.UTF16ToString(name[:]) == "Default"
}

type watchScreen struct {
	display                   int
	dc, mem, bitmap, old, dpi uintptr
	bounds                    watchRect
	pixels, prior, yuv        []byte
	encoder                   *mfEncoder
	w, h                      int
	reduced                   bool
}

func WatchAvailable() bool { return mfplat.Load() == nil && watchDPI.Find() == nil }
func OpenWatch(index int) (ScreenWatch, error) {
	if !WatchAvailable() {
		return nil, ErrNoEncoder
	}
	runtime.LockOSThread()
	if err := mfStart(); err != nil {
		runtime.UnlockOSThread()
		return nil, ErrNoEncoder
	}
	s := &watchScreen{display: index}
	fail := func(word string) (ScreenWatch, error) { s.Close(); return nil, errors.New(word) }
	if !watchUnlocked() {
		return fail("screen_locked")
	}
	s.dpi, _, _ = watchDPI.Call(^uintptr(3))
	if s.dpi == 0 {
		return fail("no_screen")
	}
	var displays watchDisplays
	watchList.Call(0, 0, watchMonitors, uintptr(unsafe.Pointer(&displays)))
	if index < 1 || index > len(displays.list) {
		return fail("no_screen")
	}
	b := displays.list[index-1]
	s.bounds = b
	w, h := int(b.right-b.x)&^1, int(b.bottom-b.y)&^1
	if w < 2 || h < 2 || w*h > 8192*4320 {
		return fail("no_screen")
	}
	s.w, s.h = w, h
	s.dc, _, _ = watchUser.NewProc("GetDC").Call(0)
	if s.dc == 0 {
		return fail("no_screen")
	}
	s.mem, _, _ = watchGDI.NewProc("CreateCompatibleDC").Call(s.dc)
	var p *byte
	header := [11]int32{40, int32(w), -int32(h), 32<<16 | 1}
	s.bitmap, _, _ = watchGDI.NewProc("CreateDIBSection").Call(s.dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&p)), 0, 0)
	if p == nil || s.mem == 0 || s.bitmap == 0 {
		return fail("no_screen")
	}
	s.old, _, _ = watchGDI.NewProc("SelectObject").Call(s.mem, s.bitmap)
	if s.old == 0 {
		return fail("no_screen")
	}
	s.pixels = unsafe.Slice(p, w*h*4)
	s.yuv = make([]byte, w*h*3/2)
	if !s.selectEncoder(false) {
		return fail("no_encoder")
	}
	return s, nil
}
func (s *watchScreen) selectEncoder(reduced bool) bool {
	bitrate := min(24000000, max(1500000, s.w*s.h*3))
	if reduced {
		bitrate /= 3
	}
	for _, hardware := range []bool{true, false} {
		e, err := mfOpen(s.w, s.h, bitrate, hardware)
		if err == nil {
			// Exercise the encoder with neutral pixels before exposing the display.
			_, err = e.encode(s.yuv, 0)
			e.close()
			if err == nil {
				e, err = mfOpen(s.w, s.h, bitrate, hardware)
			}
		}
		if err != nil {
			log.Printf("watch: step=encoder hardware=%t class=%T", hardware, err)
			continue
		}
		s.encoder = e
		s.reduced = reduced
		return true
	}
	return false
}
func (s *watchScreen) Dimensions() (int, int) { return s.w, s.h }
func (s *watchScreen) Touch(g screeninput.Gesture) error {
	if !watchUnlocked() {
		return screeninput.ErrDesktop
	}
	b := s.bounds
	target := screeninput.Screen{Display: s.display, X: int(b.x), Y: int(b.y), Width: s.w, Height: s.h, FrameWidth: s.w, FrameHeight: s.h}
	return target.Apply(g, screeninput.Send)
}
func (s *watchScreen) Close() {
	if s.encoder != nil {
		s.encoder.close()
	}
	if s.old != 0 {
		watchGDI.NewProc("SelectObject").Call(s.mem, s.old)
	}
	if s.bitmap != 0 {
		watchGDI.NewProc("DeleteObject").Call(s.bitmap)
	}
	if s.mem != 0 {
		watchGDI.NewProc("DeleteDC").Call(s.mem)
	}
	if s.dc != 0 {
		watchUser.NewProc("ReleaseDC").Call(0, s.dc)
	}
	if s.dpi != 0 {
		watchDPI.Call(s.dpi)
	}
	mfStop()
	runtime.UnlockOSThread()
}
func (s *watchScreen) Next(pts int64, reduced bool) ([]byte, error) {
	if !watchUnlocked() {
		return nil, errors.New("screen_locked")
	}
	b := s.bounds
	ok, _, _ := watchBlit.Call(s.mem, 0, 0, uintptr(s.w), uintptr(s.h), s.dc, uintptr(b.x), uintptr(b.y), 0x00cc0020)
	if ok == 0 {
		return nil, errors.New("no_screen")
	}
	var cursor struct {
		size, flags uint32
		handle      uintptr
		x, y        int32
	}
	cursor.size = uint32(unsafe.Sizeof(cursor))
	if ok, _, _ := watchCursor.Call(uintptr(unsafe.Pointer(&cursor))); ok != 0 && cursor.flags == 1 {
		watchDraw.Call(s.mem, uintptr(cursor.x-b.x), uintptr(cursor.y-b.y), cursor.handle, 0, 0, 0, 0, 3)
	}
	watchFlush.Call()
	return s.encodePixels(pts, reduced)
}
func (s *watchScreen) encodePixels(pts int64, reduced bool) ([]byte, error) {
	if bytes.Equal(s.prior, s.pixels) {
		return nil, nil
	}
	if s.reduced != reduced {
		s.encoder.close()
		s.encoder = nil
		if !s.selectEncoder(reduced) {
			return nil, ErrNoEncoder
		}
	}
	s.prior = append(s.prior[:0], s.pixels...)
	watchNV12(s.pixels, s.yuv, s.w, s.h)
	data, err := s.encoder.encode(s.yuv, pts)
	if err != nil {
		log.Printf("watch: step=encode class=%T", err)
		return nil, ErrNoEncoder
	}
	return data, nil
}

// BT.601 limited range, packed BGRA to planar Y and interleaved 4:2:0 UV.
func watchNV12(src, dst []byte, w, h int) {
	uv := w * h
	for i := 0; i < w*h; i++ {
		j := i * 4
		b, g, r := int(src[j]), int(src[j+1]), int(src[j+2])
		dst[i] = byte(16 + ((66*r + 129*g + 25*b + 128) >> 8))
		if i&1 == 0 && i/w&1 == 0 {
			dst[uv] = byte(128 + ((-38*r - 74*g + 112*b + 128) >> 8))
			dst[uv+1] = byte(128 + ((112*r - 94*g - 18*b + 128) >> 8))
			uv += 2
		}
	}
}
