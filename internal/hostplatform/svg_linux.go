package hostplatform

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
)

func SVGRenderingAvailable() bool {
	_, err := exec.LookPath("rsvg-convert")
	return err == nil
}

func NativeSVGRenderer(ctx context.Context, svg string, width, height int) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "rsvg-convert", "--format=png", "--width", strconv.Itoa(width), "--height", strconv.Itoa(height))
	cmd.Stdin = strings.NewReader(svg)
	return cmd.Output()
}
