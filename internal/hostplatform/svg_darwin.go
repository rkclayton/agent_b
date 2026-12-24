package hostplatform

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"harness/internal/quietproc"
)

const macImageConverter = "/usr/bin/sips"

func SVGRenderingAvailable() bool {
	_, err := os.Stat(macImageConverter)
	return err == nil
}

func NativeSVGRenderer(ctx context.Context, svg string, width, height int) ([]byte, error) {
	dir, err := os.MkdirTemp("", "agentb-svg-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	input, output := filepath.Join(dir, "input.svg"), filepath.Join(dir, "output.png")
	if err := os.WriteFile(input, []byte(svg), 0600); err != nil {
		return nil, err
	}
	command := quietproc.Quiet(exec.CommandContext(ctx, macImageConverter, "-s", "format", "png",
		"-z", strconv.Itoa(height), strconv.Itoa(width), input, "--out", output))
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("macOS could not render this SVG")
	}
	return os.ReadFile(output)
}
