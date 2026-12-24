package hostplatform

import (
	"bytes"
	"image/png"
	"testing"
)

func TestMacNativeSVGRenderer(t *testing.T) {
	data, err := NativeSVGRenderer(t.Context(), `<svg xmlns="http://www.w3.org/2000/svg" width="20" height="10" viewBox="0 0 20 10"><rect width="10" height="10" fill="red"/></svg>`, 40, 20)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 40 || img.Bounds().Dy() != 20 {
		t.Fatalf("image bounds %v", img.Bounds())
	}
	r, g, b, a := img.At(5, 10).RGBA()
	_, _, _, clear := img.At(35, 10).RGBA()
	if r <= g || r <= b || a == 0 || clear != 0 {
		t.Fatalf("unexpected colour or opacity: %d %d %d %d %d", r, g, b, a, clear)
	}
}
