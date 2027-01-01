package kokoro

import (
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func load(dir string) (uintptr, func(), error) {
	path := filepath.Join(dir, "bin", "onnxruntime.dll")
	if err := verify(path, "8ec7773555ab9264d8238245c516e6cc3d9a50427e6188879e0bc3b6db354bbd"); err != nil {
		return 0, nil, err
	}
	h, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32|windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR)
	if err != nil {
		return 0, nil, err
	}
	fn, err := windows.GetProcAddress(h, "OrtGetApiBase")
	return fn, func() { windows.FreeLibrary(h) }, err
}
func nativePath(s string) unsafe.Pointer {
	p, _ := windows.UTF16PtrFromString(s)
	return unsafe.Pointer(p)
}
