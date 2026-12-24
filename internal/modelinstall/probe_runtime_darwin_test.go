package modelinstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestMacRuntimePreflightReadsExecutableWithoutStartingIt(t *testing.T) {
	if runtime.GOARCH != "arm64" {
		t.Skip("the macOS model catalog ships an arm64 runtime")
	}
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if fixture := os.Getenv("AGENTB_MAC_RUNTIME_FIXTURE"); fixture != "" {
		path = fixture
	}
	started := time.Now()
	if err := probeRuntime(context.Background(), path); err != nil {
		t.Fatalf("valid runtime: %v", err)
	}
	t.Logf("runtime preflight completed in %s", time.Since(started))
	bad := filepath.Join(t.TempDir(), "llama-server")
	if err := os.WriteFile(bad, []byte("invalid Mach-O"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := probeRuntime(context.Background(), bad); err == nil {
		t.Fatal("accepted an invalid executable")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := probeRuntime(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled preflight: %v", err)
	}
}
