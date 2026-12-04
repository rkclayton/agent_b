//go:build windows

package ocr

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	roActivateInstance    = combase.NewProc("RoActivateInstance")
	iidPdfDocumentStatics = guid{0x433a0b5f, 0xc007, 0x4788, [8]byte{0x90, 0xf2, 0x08, 0x14, 0x3d, 0x92, 0x25, 0x99}}
	iidPdfPageOptions     = guid{0x3c98056f, 0xb7cf, 0x4c29, [8]byte{0x9a, 0x04, 0x52, 0xd9, 0x02, 0x67, 0xf4, 0x25}}
)

// ExtractPDF renders each page of a PDF with the Windows inbox PDF renderer
// (Windows.Data.Pdf) and recognizes it with the same OCR engine as images
// the route for a scanned PDF, one with no text layer. Pages are
// joined under "## Page n" headings; a page with no text is skipped.
func ExtractPDF(ctx context.Context, path string, progress func(int, int)) (string, int, int, bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := roInitialize.Call(1) // RO_INIT_MULTITHREADED
	if failed(hr) {
		return "", 0, 0, false, fmt.Errorf("initialize Windows Runtime: HRESULT 0x%08x", uint32(hr))
	}
	defer roUninitialize.Call()
	engine, err := newEngine()
	if err != nil {
		return "", 0, 0, false, err
	}
	defer release(engine)

	document, file, count, err := openPDFDocument(path)
	if err != nil {
		return "", 0, 0, false, err
	}
	defer release(file)
	defer release(document)
	var output strings.Builder
	read, stopped := 0, false
	for index := uint32(0); index < count; index++ {
		if ctx.Err() != nil {
			stopped = true
			break
		}
		text, pageErr := recognizePDFPage(engine, document, index)
		if pageErr != nil && !errors.Is(pageErr, ErrNoText) {
			return "", read, int(count), false, fmt.Errorf("page %d: %w", index+1, pageErr)
		}
		read = int(index + 1)
		if pageErr == nil {
			fmt.Fprintf(&output, "## Page %d\n\n%s\n\n", index+1, text)
		}
		if progress != nil {
			progress(read, int(count))
		}
	}
	if ctx.Err() != nil && read < int(count) {
		stopped = true
	}
	if output.Len() == 0 {
		return "", read, int(count), stopped, ErrNoText
	}
	return output.String(), read, int(count), stopped, nil
}

func openPDFDocument(path string) (document, file *inspectable, count uint32, err error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, 0, err
	}
	wide, err := syscall.UTF16PtrFromString(absolute)
	if err != nil {
		return nil, nil, 0, err
	}
	var input *inspectable
	hr, _, _ := createRandomAccessOnFile.Call(uintptr(unsafe.Pointer(wide)), 0, uintptr(unsafe.Pointer(&iidRandomAccessStream)), uintptr(unsafe.Pointer(&input)))
	if failed(hr) {
		return nil, nil, 0, fmt.Errorf("open PDF: HRESULT 0x%08x", uint32(hr))
	}
	defer func() {
		if err != nil {
			release(input)
		}
	}()

	statics, err := activationFactory("Windows.Data.Pdf.PdfDocument", &iidPdfDocumentStatics)
	if err != nil {
		return nil, nil, 0, err
	}
	defer release(statics)
	// IPdfDocumentStatics: LoadFromFileAsync 6, LoadFromFileWithPasswordAsync 7,
	// LoadFromStreamAsync 8.
	var loading *inspectable
	hr, _, _ = syscall.SyscallN(statics.vtable[8], uintptr(unsafe.Pointer(statics)), uintptr(unsafe.Pointer(input)), uintptr(unsafe.Pointer(&loading)))
	if failed(hr) {
		return nil, nil, 0, fmt.Errorf("load PDF: HRESULT 0x%08x", uint32(hr))
	}
	defer release(loading)
	document, err = asyncResult(loading)
	if err != nil {
		return nil, nil, 0, err
	}
	// IPdfDocument: GetPage 6, get_PageCount 7.
	hr, _, _ = syscall.SyscallN(document.vtable[7], uintptr(unsafe.Pointer(document)), uintptr(unsafe.Pointer(&count)))
	if failed(hr) {
		release(document)
		return nil, nil, 0, fmt.Errorf("count PDF pages: HRESULT 0x%08x", uint32(hr))
	}
	return document, input, count, nil
}

// RenderPDFPage draws one page into a caller-owned empty file. The original PDF is read-only.
func RenderPDFPage(source, target string, pageNumber, maxPixels int) (int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := roInitialize.Call(1)
	if failed(hr) {
		return 0, fmt.Errorf("initialize Windows Runtime: HRESULT 0x%08x", uint32(hr))
	}
	defer roUninitialize.Call()
	document, file, count, err := openPDFDocument(source)
	if err != nil {
		return 0, err
	}
	defer release(file)
	defer release(document)
	if pageNumber < 1 || pageNumber > int(count) || maxPixels < 1 {
		return int(count), fmt.Errorf("invalid preview page or size")
	}
	var page *inspectable
	hr, _, _ = syscall.SyscallN(document.vtable[6], uintptr(unsafe.Pointer(document)), uintptr(pageNumber-1), uintptr(unsafe.Pointer(&page)))
	if failed(hr) {
		return int(count), fmt.Errorf("get preview page: HRESULT 0x%08x", uint32(hr))
	}
	defer release(page)
	wide, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return int(count), err
	}
	var stream *inspectable
	hr, _, _ = createRandomAccessOnFile.Call(uintptr(unsafe.Pointer(wide)), 1, uintptr(unsafe.Pointer(&iidRandomAccessStream)), uintptr(unsafe.Pointer(&stream)))
	if failed(hr) {
		return int(count), fmt.Errorf("open preview output: HRESULT 0x%08x", uint32(hr))
	}
	defer release(stream)
	return int(count), renderPDFPreview(page, stream, maxPixels)
}

func renderPDFPreview(page, stream *inspectable, maxPixels int) error {
	var size struct{ width, height float32 }
	hr, _, _ := syscall.SyscallN(page.vtable[10], uintptr(unsafe.Pointer(page)), uintptr(unsafe.Pointer(&size)))
	width, height := float64(size.width), float64(size.height)
	largest := max(width, height)
	if failed(hr) || width <= 0 || height <= 0 || math.IsInf(largest, 0) || math.IsNaN(largest) {
		return fmt.Errorf("read preview page size")
	}
	instance, err := activateInstance("Windows.Data.Pdf.PdfPageRenderOptions")
	if err != nil {
		return err
	}
	defer release(instance)
	options, err := query(instance, &iidPdfPageOptions)
	if err != nil {
		return err
	}
	defer release(options)
	scale := float64(min(maxPixels, 1200)) / largest
	// IPdfPageRenderOptions: SetDestinationWidth 9, SetDestinationHeight 11.
	for _, setting := range []struct {
		slot int
		size float64
	}{{9, width}, {11, height}} {
		hr, _, _ = syscall.SyscallN(options.vtable[setting.slot], uintptr(unsafe.Pointer(options)), uintptr(max(1, math.Round(setting.size*scale))))
		if failed(hr) {
			return fmt.Errorf("set preview size: HRESULT 0x%08x", uint32(hr))
		}
	}
	var rendering *inspectable
	hr, _, _ = syscall.SyscallN(page.vtable[7], uintptr(unsafe.Pointer(page)), uintptr(unsafe.Pointer(stream)), uintptr(unsafe.Pointer(options)), uintptr(unsafe.Pointer(&rendering)))
	if failed(hr) {
		return fmt.Errorf("render PDF preview: HRESULT 0x%08x", uint32(hr))
	}
	defer release(rendering)
	_, err = asyncResult(rendering)
	return err
}

// recognizePDFPage renders one page to an in-memory PNG stream and recognizes it.
func recognizePDFPage(engine, document *inspectable, index uint32) (string, error) {
	var page *inspectable
	hr, _, _ := syscall.SyscallN(document.vtable[6], uintptr(unsafe.Pointer(document)), uintptr(index), uintptr(unsafe.Pointer(&page)))
	if failed(hr) {
		return "", fmt.Errorf("get PDF page: HRESULT 0x%08x", uint32(hr))
	}
	defer release(page)
	memory, err := activateInstance("Windows.Storage.Streams.InMemoryRandomAccessStream")
	if err != nil {
		return "", err
	}
	defer release(memory)
	stream, err := query(memory, &iidRandomAccessStream)
	if err != nil {
		return "", err
	}
	defer release(stream)
	// IPdfPage: RenderToStreamAsync 6 (PNG at the page's own size).
	var rendering *inspectable
	hr, _, _ = syscall.SyscallN(page.vtable[6], uintptr(unsafe.Pointer(page)), uintptr(unsafe.Pointer(stream)), uintptr(unsafe.Pointer(&rendering)))
	if failed(hr) {
		return "", fmt.Errorf("render PDF page: HRESULT 0x%08x", uint32(hr))
	}
	defer release(rendering)
	if _, err := asyncResult(rendering); err != nil {
		return "", err
	}
	// IRandomAccessStream: Seek 11.
	hr, _, _ = syscall.SyscallN(stream.vtable[11], uintptr(unsafe.Pointer(stream)), 0)
	if failed(hr) {
		return "", fmt.Errorf("rewind rendered page: HRESULT 0x%08x", uint32(hr))
	}
	return recognizeStream(engine, stream)
}

func activateInstance(name string) (*inspectable, error) {
	encoded := utf16.Encode([]rune(name))
	var className uintptr
	hr, _, _ := windowsCreateString.Call(uintptr(unsafe.Pointer(&encoded[0])), uintptr(len(encoded)), uintptr(unsafe.Pointer(&className)))
	if failed(hr) {
		return nil, fmt.Errorf("create Windows Runtime class name: HRESULT 0x%08x", uint32(hr))
	}
	defer windowsDeleteString.Call(className)
	var instance *inspectable
	hr, _, _ = roActivateInstance.Call(className, uintptr(unsafe.Pointer(&instance)))
	if failed(hr) {
		return nil, fmt.Errorf("activate %s: HRESULT 0x%08x", name, uint32(hr))
	}
	return instance, nil
}
