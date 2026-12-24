//go:build !linux && !darwin

package hostplatform

import (
	"context"
	"errors"
)

func SVGRenderingAvailable() bool { return Desktop }
func NativeSVGRenderer(context.Context, string, int, int) ([]byte, error) {
	return nil, errors.New("native SVG renderer unavailable")
}
