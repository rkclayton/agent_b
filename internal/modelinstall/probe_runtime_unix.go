//go:build !windows && !darwin

package modelinstall

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"harness/internal/quietproc"
)

func probeRuntime(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := quietproc.Quiet(exec.CommandContext(ctx, path, "--version")).Run(); err != nil {
		return errors.New("Runtime could not load.")
	}
	return nil
}
