package hostplatform

import (
	"bytes"
	"image/png"
	"testing"
)

func TestLinuxNativeSVGRenderer(t *testing.T) {
	if !SVGRenderingAvailable() {
		t.Skip("install librsvg2-bin for native SVG rendering")
	}
	picture, err := NativeSVGRenderer(t.Context(), `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 24"><rect width="32" height="24" fill="red"/></svg>`, 64, 48)
	if err != nil {
		t.Fatal(err)
	}
	image, err := png.Decode(bytes.NewReader(picture))
	if err != nil {
		t.Fatal(err)
	}
	if image.Bounds().Dx() != 64 || image.Bounds().Dy() != 48 {
		t.Fatal(image.Bounds())
	}
	r, g, b, a := image.At(20, 20).RGBA()
	if r != 65535 || g != 0 || b != 0 || a != 65535 {
		t.Fatalf("unexpected rendered pixel: %d %d %d %d", r, g, b, a)
	}
}
