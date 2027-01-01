// Package kokoro runs the local speech pack's fixed-shape export directly.
package kokoro

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego"
)

func verify(path, digest string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != digest {
		return errors.New("speech pack hash mismatch")
	}
	return nil
}

// The offsets below are the stable OrtApi v19 function table from
// microsoft/onnxruntime v1.19.0, include/onnxruntime/core/session/onnxruntime_c_api.h.
// Only pointers and integer arguments cross the ABI. No callbacks.
type Engine struct {
	env, session, memory                      uintptr
	unload                                    func()
	releaseEnv, releaseSession, releaseMemory func(uintptr)
	releaseStatus, releaseValue, releaseInfo  func(uintptr)
	message                                   func(uintptr) string
	tensor                                    func(uintptr, unsafe.Pointer, uintptr, *int64, uintptr, int32, *uintptr) uintptr
	run                                       func(uintptr, uintptr, **byte, *uintptr, uintptr, **byte, uintptr, *uintptr) uintptr
	data                                      func(uintptr, *unsafe.Pointer) uintptr
	info, count                               func(uintptr, *uintptr) uintptr
}

func (e *Engine) check(status uintptr) error {
	if status == 0 {
		return nil
	}
	defer e.releaseStatus(status)
	return errors.New(e.message(status))
}

func (e *Engine) Close() {
	if e.memory != 0 {
		e.releaseMemory(e.memory)
	}
	if e.session != 0 {
		e.releaseSession(e.session)
	}
	if e.env != 0 {
		e.releaseEnv(e.env)
	}
	if e.unload != nil {
		e.unload()
	}
	*e = Engine{}
}

func Open(root, dir string) (*Engine, error) {
	model := filepath.Join(root, "kokoro-e2e.onnx")
	if err := verify(model, "e2cc97637ae49e7322d8b2eecd35f80a66b184463f302d5a9e02f543d086075a"); err != nil {
		return nil, err
	}
	if err := verify(model+".data", "ca3c8597908bb706b225f4bdc138343928fef0dcc3509362b18d0416790a1eba"); err != nil {
		return nil, err
	}
	fn, unload, err := load(filepath.Join(root, dir))
	e := &Engine{unload: unload}
	ok := false
	defer func() {
		if !ok {
			e.Close()
		}
	}()
	if err != nil {
		return nil, err
	}
	var base func() *uintptr
	purego.RegisterFunc(&base, fn)
	var getAPI func(uint32) *[101]uintptr
	purego.RegisterFunc(&getAPI, *base())
	api := getAPI(19)
	if api == nil {
		return nil, errors.New("missing ONNX Runtime API 19")
	}
	var createEnv func(int32, string, *uintptr) uintptr
	var disable func(uintptr) uintptr
	var newOptions func(*uintptr) uintptr
	var threads func(uintptr, int32) uintptr
	var session func(uintptr, unsafe.Pointer, uintptr, *uintptr) uintptr
	var memory func(int32, int32, *uintptr) uintptr
	var releaseOptions func(uintptr)
	for index, target := range map[int]any{
		2: &e.message, 3: &createEnv, 6: &disable, 7: &session, 9: &e.run, 10: &newOptions, 24: &threads,
		49: &e.tensor, 51: &e.data, 64: &e.count, 65: &e.info, 69: &memory, 92: &e.releaseEnv, 93: &e.releaseStatus,
		94: &e.releaseMemory, 95: &e.releaseSession, 96: &e.releaseValue, 99: &e.releaseInfo, 100: &releaseOptions,
	} {
		purego.RegisterFunc(target, api[index])
	}
	if err = e.check(createEnv(3, "speech", &e.env)); err != nil {
		return nil, err
	}
	if err = e.check(disable(e.env)); err != nil {
		return nil, err
	}
	var opt uintptr
	if err = e.check(newOptions(&opt)); err != nil {
		return nil, err
	}
	defer releaseOptions(opt)
	if err = e.check(threads(opt, int32(min(6, max(1, runtime.NumCPU()/2))))); err != nil {
		return nil, err
	}
	if err = e.check(session(e.env, nativePath(model), opt, &e.session)); err != nil {
		return nil, err
	}
	if err = e.check(memory(1, 0, &e.memory)); err != nil {
		return nil, err
	}
	ok = true
	return e, nil
}

func cName(s string) *byte { return &append([]byte(s), 0)[0] }

var ErrCapacity = errors.New("speech exceeds output tensor")

func (e *Engine) Infer(ids []int64, voice []byte, speed float32) ([]float32, error) {
	n := len(ids)
	if n == 0 || n > 126 || len(voice) != 510*1024 {
		return nil, errors.New("invalid speech inputs")
	}
	var tokens, mask [128]int64
	copy(tokens[1:], ids)
	for i := range n + 2 {
		mask[i] = 1
	}
	var phases [9]float32
	for i := range phases {
		phases[i] = rand.Float32()
	}
	// The model keeps references to these arrays until Run returns.
	var pins runtime.Pinner
	defer pins.Unpin()
	var inputs [5]uintptr
	for i, t := range []struct {
		data  unsafe.Pointer
		bytes uintptr
		shape []int64
		kind  int32
	}{
		{unsafe.Pointer(&tokens[0]), 1024, []int64{1, 128}, 7},
		{unsafe.Pointer(&mask[0]), 1024, []int64{1, 128}, 7},
		{unsafe.Pointer(&voice[(n-1)*1024]), 1024, []int64{1, 256}, 1},
		{unsafe.Pointer(&speed), 4, []int64{1}, 1},
		{unsafe.Pointer(&phases[0]), 36, []int64{1, 9}, 1},
	} {
		pins.Pin(t.data)
		if err := e.check(e.tensor(e.memory, t.data, t.bytes, &t.shape[0], uintptr(len(t.shape)), t.kind, &inputs[i])); err != nil {
			return nil, err
		}
		defer e.releaseValue(inputs[i])
	}
	names := []*byte{cName("input_ids"), cName("attention_mask"), cName("ref_s"), cName("speed"), cName("random_phases")}
	out := []*byte{cName("audio"), cName("audio_length_samples")}
	var values [2]uintptr
	defer func() {
		for _, v := range values {
			if v != 0 {
				e.releaseValue(v)
			}
		}
	}()
	if err := e.check(e.run(e.session, 0, &names[0], &inputs[0], 5, &out[0], 2, &values[0])); err != nil {
		return nil, err
	}
	var info, size uintptr
	if err := e.check(e.info(values[0], &info)); err != nil {
		return nil, err
	}
	defer e.releaseInfo(info)
	if err := e.check(e.count(info, &size)); err != nil {
		return nil, err
	}
	var audio, length unsafe.Pointer
	if err := e.check(e.data(values[0], &audio)); err != nil {
		return nil, err
	}
	if err := e.check(e.data(values[1], &length)); err != nil {
		return nil, err
	}
	samples := *(*int64)(length)
	if samples <= 0 || samples+4800 > int64(size) {
		return nil, ErrCapacity
	}
	return append([]float32(nil), unsafe.Slice((*float32)(audio), samples)...), nil
}
