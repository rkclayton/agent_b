package delivery

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

type shellObject struct{ methods *[23]uintptr }

func (o *shellObject) call(slot int, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(o.methods[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(hr) < 0 {
		return fmt.Errorf("file operation %d HRESULT %#x", slot, uint32(hr))
	}
	return nil
}

// FOFX_RECYCLEONDELETE with no UI. Never retry with permanent removal.
func recycle(path string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ole := syscall.NewLazyDLL("ole32.dll")
	hr, _, _ := ole.NewProc("CoInitializeEx").Call(0, 2)
	if int32(hr) < 0 {
		return fmt.Errorf("initialize shell HRESULT %#x", uint32(hr))
	}
	defer ole.NewProc("CoUninitialize").Call()
	cls := syscall.GUID{Data1: 0x3ad05575, Data2: 0x8857, Data3: 0x4850, Data4: [8]byte{0x92, 0x77, 0x11, 0xb8, 0x5b, 0xdb, 0x8e, 0x09}}
	iid := syscall.GUID{Data1: 0x947aab5f, Data2: 0x0a5c, Data3: 0x4c13, Data4: [8]byte{0xb4, 0xd6, 0x4b, 0xf7, 0x83, 0x6f, 0xc9, 0xf8}}
	sid := syscall.GUID{Data1: 0x43826d1e, Data2: 0xe718, Data3: 0x42ee, Data4: [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}
	var op, item *shellObject
	hr, _, _ = ole.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&cls)), 0, 1, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&op)))
	if int32(hr) < 0 {
		return fmt.Errorf("create file operation HRESULT %#x", uint32(hr))
	}
	defer op.call(2)
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	hr, _, _ = syscall.NewLazyDLL("shell32.dll").NewProc("SHCreateItemFromParsingName").Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&sid)), uintptr(unsafe.Pointer(&item)))
	if int32(hr) < 0 {
		return fmt.Errorf("open shell item HRESULT %#x", uint32(hr))
	}
	defer item.call(2)
	if err = op.call(5, 0x80000|0x614); err != nil {
		return err
	}
	if err = op.call(18, uintptr(unsafe.Pointer(item)), 0); err != nil {
		return err
	}
	if err = op.call(21); err != nil {
		return err
	}
	var aborted int32
	if err = op.call(22, uintptr(unsafe.Pointer(&aborted))); err != nil {
		return err
	}
	if aborted != 0 {
		return fmt.Errorf("recycle cancelled")
	}
	return nil
}
