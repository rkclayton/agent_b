package modelinstall

import (
	"context"
	"debug/macho"
	"errors"
	"fmt"
	"os"
)

// The verified archive establishes provenance. Preflight checks the executable
// format, and the server's readiness response verifies actual startup.
func probeRuntime(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open the verified macOS runtime: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("inspect the verified macOS runtime: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return errors.New("the macOS runtime is missing its executable mode")
	}
	executable, err := macho.NewFile(file)
	if err != nil || executable.Type != macho.TypeExec || executable.Cpu != macho.CpuArm64 {
		return errors.New("the macOS runtime is not an Apple silicon executable")
	}
	return ctx.Err()
}
