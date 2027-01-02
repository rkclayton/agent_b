//go:build windows && (amd64 || arm64)

package hostplatform

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Media Foundation attributes and IMFTransform methods follow the Windows SDK
// mfapi.h, mfobjects.h and mftransform.h. The encoder lives on one MTA thread.
var mfplat = windows.NewLazySystemDLL("mfplat.dll")
var oleWatch = windows.NewLazySystemDLL("ole32.dll")

type mfObject struct{ vt *[64]uintptr }

func mfGUID(id string) *windows.GUID {
	g, err := windows.GUIDFromString("{" + id + "}")
	if err != nil {
		panic(err)
	}
	return &g
}

type mfError uint32

func (e mfError) Error() string { return fmt.Sprintf("video transform: %08x", uint32(e)) }
func mfResult(hr uintptr) error {
	if int32(hr) < 0 {
		return mfError(hr)
	}
	return nil
}

//go:uintptrescapes
func (o *mfObject) call(i int, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(o.vt[i], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return mfResult(hr)
}
func (o *mfObject) release() {
	if o != nil {
		o.call(2)
	}
}

//go:uintptrescapes
func mfInvoke(proc string, args ...uintptr) error {
	p := mfplat.NewProc(proc)
	if err := p.Find(); err != nil {
		return err
	}
	hr, _, _ := p.Call(args...)
	return mfResult(hr)
}

type mfEncoder struct {
	activation, transform, events *mfObject
	name                          string
	size                          uint32
	need, ready                   int
}

func (e *mfEncoder) close() {
	if e.transform != nil {
		e.transform.call(23, 0, 0)
		e.transform.call(23, 0x10000001, 0)
	}
	e.events.release()
	e.transform.release()
	if e.activation != nil {
		e.activation.call(34)
		e.activation.release()
	}
}
func mfStart() error {
	if err := mfplat.Load(); err != nil {
		return err
	}
	hr, _, _ := oleWatch.NewProc("CoInitializeEx").Call(0, 0)
	if err := mfResult(hr); err != nil {
		return err
	}
	if err := mfInvoke("MFStartup", 0x20070, 1); err != nil {
		oleWatch.NewProc("CoUninitialize").Call()
		return err
	}
	return nil
}
func mfStop() { mfInvoke("MFShutdown"); oleWatch.NewProc("CoUninitialize").Call() }

const mfVideo = "73646976-0000-0010-8000-00aa00389b71"
const mfAVC = "34363248-0000-0010-8000-00aa00389b71"
const mfNV12 = "3231564e-0000-0010-8000-00aa00389b71"

func mfOpen(w, h, bitrate int, hardware bool) (*mfEncoder, error) {
	var array **mfObject
	var count uint32
	flags := uintptr(0x41)
	if hardware {
		flags = 0x44
	}
	out := [2]windows.GUID{*mfGUID(mfVideo), *mfGUID(mfAVC)}
	category := mfGUID("f79eac7d-e545-4387-bdee-d647d7bde42a")
	var err error
	if runtime.GOARCH == "arm64" {
		// Windows ARM64 passes a sixteen-byte aggregate by value in two registers.
		words := (*[2]uintptr)(unsafe.Pointer(category))
		err = mfInvoke("MFTEnumEx", words[0], words[1], flags, 0, uintptr(unsafe.Pointer(&out)), uintptr(unsafe.Pointer(&array)), uintptr(unsafe.Pointer(&count)))
	} else {
		err = mfInvoke("MFTEnumEx", uintptr(unsafe.Pointer(category)), flags, 0, uintptr(unsafe.Pointer(&out)), uintptr(unsafe.Pointer(&array)), uintptr(unsafe.Pointer(&count)))
	}
	if err != nil {
		return nil, err
	}
	defer oleWatch.NewProc("CoTaskMemFree").Call(uintptr(unsafe.Pointer(array)))
	list := unsafe.Slice(array, count)
	defer func() {
		for _, o := range list {
			o.release()
		}
	}()
	err = errors.New("no_encoder")
	for _, a := range list {
		a.call(1)
		e := &mfEncoder{activation: a}
		if err = e.configure(w, h, bitrate, hardware); err == nil {
			return e, nil
		}
		e.close()
	}
	return nil, err
}
func (e *mfEncoder) configure(w, h, bitrate int, hardware bool) error {
	var buf [256]uint16
	e.activation.call(12, uintptr(unsafe.Pointer(mfGUID("314ffbae-5b41-4c95-9c19-4e7d586face3"))), uintptr(unsafe.Pointer(&buf[0])), 256, 0)
	e.name = windows.UTF16ToString(buf[:])
	if err := e.activation.call(33, uintptr(unsafe.Pointer(mfGUID("bf94c121-5b05-4e6f-8000-ba598961414d"))), uintptr(unsafe.Pointer(&e.transform))); err != nil {
		return err
	}
	t := e.transform
	var attr *mfObject
	if err := t.call(8, uintptr(unsafe.Pointer(&attr))); err == nil {
		defer attr.release()
		if hardware {
			if err := attr.call(21, uintptr(unsafe.Pointer(mfGUID("e5666d6b-3422-4eb6-a421-da7db1f8e207"))), 1); err != nil {
				return err
			}
			if err := t.call(0, uintptr(unsafe.Pointer(mfGUID("2cd0bd52-bcd5-4b89-b62c-eadc0c031e7d"))), uintptr(unsafe.Pointer(&e.events))); err != nil {
				return err
			}
		}
		attr.call(21, uintptr(unsafe.Pointer(mfGUID("9c27891a-ed7a-40e1-88e8-b22727a024ee"))), 1)
	} else if hardware {
		return err
	}
	var api *mfObject
	if t.call(0, uintptr(unsafe.Pointer(mfGUID("901db4c7-31ce-41a2-85dc-8fa0bf41b8da"))), uintptr(unsafe.Pointer(&api))) == nil {
		defer api.release()
		value := [3]uint64{11, 65535}
		api.call(9, uintptr(unsafe.Pointer(mfGUID("9c27891a-ed7a-40e1-88e8-b22727a024ee"))), uintptr(unsafe.Pointer(&value)))
		api.call(9, uintptr(unsafe.Pointer(mfGUID("143a0ff6-a131-43da-b898-98fbb8ec378e"))), uintptr(unsafe.Pointer(&value)))
		value = [3]uint64{19, 20}
		api.call(9, uintptr(unsafe.Pointer(mfGUID("98332df8-03cd-476b-89fa-3f9e442dec9f"))), uintptr(unsafe.Pointer(&value)))
	}
	for i, sub := range []string{mfAVC, mfNV12} {
		var media *mfObject
		if err := mfInvoke("MFCreateMediaType", uintptr(unsafe.Pointer(&media))); err != nil {
			return err
		}
		defer media.release()
		for _, err := range []error{
			media.call(24, uintptr(unsafe.Pointer(mfGUID("48eba18e-f8c9-4687-bf11-0a74c9f96a8f"))), uintptr(unsafe.Pointer(mfGUID(mfVideo)))),
			media.call(24, uintptr(unsafe.Pointer(mfGUID("f7e34c9a-42e8-4714-b74b-cb29d72c35e5"))), uintptr(unsafe.Pointer(mfGUID(sub)))),
			media.call(22, uintptr(unsafe.Pointer(mfGUID("1652c33d-d6b2-4012-b834-72030849a37d"))), uintptr(w)<<32|uintptr(h)),
			media.call(22, uintptr(unsafe.Pointer(mfGUID("c459a2e8-3d2c-4e44-b132-fee5156c7bb0"))), 30<<32|1),
			media.call(22, uintptr(unsafe.Pointer(mfGUID("c6376a1e-8d0a-4027-be45-6d9a0ad39bb6"))), 1<<32|1),
			media.call(21, uintptr(unsafe.Pointer(mfGUID("e2724bb8-e676-4806-b4b2-a8d6efb44ccd"))), 2),
		} {
			if err != nil {
				return err
			}
		}
		if i == 0 {
			media.call(21, uintptr(unsafe.Pointer(mfGUID("20332624-fb0d-4d9e-bd0d-cbf6786c102e"))), uintptr(bitrate))
			media.call(21, uintptr(unsafe.Pointer(mfGUID("ad76a80b-2d5c-4e0b-b375-64e520137036"))), 66)
		}
		if err := t.call(16-i, 0, uintptr(unsafe.Pointer(media)), 0); err != nil {
			return fmt.Errorf("type %d: %w", i, err)
		}
	}
	var info [3]uint32
	if err := t.call(7, 0, uintptr(unsafe.Pointer(&info))); err != nil {
		return err
	}
	if info[0]&0x100 == 0 {
		e.size = max(info[1], uint32(w*h*2))
	}
	if err := t.call(23, 0x10000000, 0); err != nil {
		return err
	}
	return t.call(23, 0x10000003, 0)
}
func mfSample(size uint32, data []byte) (*mfObject, error) {
	var b, s *mfObject
	if err := mfInvoke("MFCreateMemoryBuffer", uintptr(size), uintptr(unsafe.Pointer(&b))); err != nil {
		return nil, err
	}
	defer b.release()
	if data != nil {
		var p *byte
		if err := b.call(3, uintptr(unsafe.Pointer(&p)), 0, 0); err != nil {
			return nil, err
		}
		copy(unsafe.Slice(p, size), data)
		b.call(4)
		if err := b.call(6, uintptr(len(data))); err != nil {
			return nil, err
		}
	}
	if err := mfInvoke("MFCreateSample", uintptr(unsafe.Pointer(&s))); err != nil {
		return nil, err
	}
	if err := s.call(42, uintptr(unsafe.Pointer(b))); err != nil {
		s.release()
		return nil, err
	}
	return s, nil
}
func (e *mfEncoder) event() error {
	var ev *mfObject
	if err := e.events.call(3, 1, uintptr(unsafe.Pointer(&ev))); err != nil {
		if err == mfError(0xc00d3e80) {
			time.Sleep(time.Millisecond)
			return nil
		}
		return err
	}
	defer ev.release()
	var kind, status uint32
	ev.call(33, uintptr(unsafe.Pointer(&kind)))
	ev.call(35, uintptr(unsafe.Pointer(&status)))
	if kind == 601 {
		e.need++
	}
	if kind == 602 {
		e.ready++
	}
	return mfResult(uintptr(status))
}
func (e *mfEncoder) encode(data []byte, pts int64) ([]byte, error) {
	deadline := time.Now().Add(time.Second)
	if e.events != nil {
		for e.need == 0 {
			if time.Now().After(deadline) {
				return nil, errors.New("encoder input unavailable")
			}
			if err := e.event(); err != nil {
				return nil, err
			}
		}
		e.need--
	}
	sample, err := mfSample(uint32(len(data)), data)
	if err != nil {
		return nil, err
	}
	defer sample.release()
	sample.call(36, uintptr(pts*10))
	sample.call(38, 10000000/30)
	if err = e.transform.call(24, 0, uintptr(unsafe.Pointer(sample)), 0); err != nil {
		return nil, err
	}
	return e.output(deadline)
}
func (e *mfEncoder) output(deadline time.Time) ([]byte, error) {
	var err error
	for {
		if e.events != nil {
			for e.ready == 0 {
				if time.Now().After(deadline) {
					return nil, errors.New("encoder output unavailable")
				}
				if err := e.event(); err != nil {
					return nil, err
				}
			}
			e.ready--
		}
		var out struct {
			stream uint32
			sample *mfObject
			status uint32
			events *mfObject
		}
		if e.size != 0 {
			out.sample, err = mfSample(e.size, nil)
			if err != nil {
				return nil, err
			}
		}
		var status uint32
		err = e.transform.call(25, 0, 1, uintptr(unsafe.Pointer(&out)), uintptr(unsafe.Pointer(&status)))
		out.events.release()
		if err == mfError(0xc00d6d61) && time.Now().Before(deadline) {
			out.sample.release()
			var format *mfObject
			if err = e.transform.call(14, 0, 0, uintptr(unsafe.Pointer(&format))); err != nil {
				return nil, err
			}
			err = e.transform.call(16, 0, uintptr(unsafe.Pointer(format)), 0)
			format.release()
			if err != nil {
				return nil, err
			}
			continue
		}
		defer out.sample.release()
		if err != nil {
			return nil, err
		}
		if out.sample == nil {
			return nil, errors.New("empty encoder output")
		}
		var b *mfObject
		if err = out.sample.call(41, uintptr(unsafe.Pointer(&b))); err != nil {
			return nil, err
		}
		defer b.release()
		var p *byte
		var size uint32
		if err = b.call(3, uintptr(unsafe.Pointer(&p)), 0, uintptr(unsafe.Pointer(&size))); err != nil {
			return nil, err
		}
		defer b.call(4)
		result := append([]byte(nil), unsafe.Slice(p, size)...)
		runtime.KeepAlive(e)
		return result, nil
	}
}
