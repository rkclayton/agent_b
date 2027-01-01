//go:build !windows

package kokoro

import (
	"path/filepath"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego"
)

func load(dir string) (uintptr, func(), error) {
	path := filepath.Join(dir, "lib", "speech", "libonnxruntime.so.1.19.0")
	hash := "066897d440faec47b26ab002787511a5011c781e7188581a5bf3070dd993aafb"
	if runtime.GOARCH == "arm64" {
		hash = "41ecd2c289234527d6f749fb0c8d62d12164ee17f7c32feacceb8341a43a21ed"
	}
	if err := verify(path, hash); err != nil {
		return 0, nil, err
	}
	h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return 0, nil, err
	}
	fn, err := purego.Dlsym(h, "OrtGetApiBase")
	return fn, func() { purego.Dlclose(h) }, err
}
func nativePath(s string) unsafe.Pointer { return unsafe.Pointer(&append([]byte(s), 0)[0]) }
