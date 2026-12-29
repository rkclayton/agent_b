//go:build linux || darwin

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestLinuxGracefulStopRecordsUserCause2qq verifies the CLEAN ENDS fix:
// a graceful SIGTERM stop records cause=user, not cause=killed.
// A SIGKILL still leaves no exit_cause, and the next start reports it as unclean.
func TestLinuxGracefulStopRecordsUserCause2qq(t *testing.T) {
	binary := os.Getenv("AGENTB_LINUX_TEST_BIN")
	if binary == "" {
		t.Skip("run with the Linux archive's tested executable")
	}
	dir := t.TempDir()

	// Start a process and gracefully stop it with SIGTERM.
	cmd := exec.Command(binary, "--data-root", dir)
	cmd.Env = append(os.Environ(), "AGENTB_CONFIG=", "AGENTB_UPDATE_SOURCE_URL=")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait after SIGTERM: %v", err)
	}

	// The marker must record exit_cause=user, not killed.
	markerPath := filepath.Join(dir, "agent_b-run.json")
	data, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	if !strings.Contains(string(data), `"exit_cause":"user"`) {
		t.Fatalf("marker after SIGTERM = %s, want exit_cause=user", data)
	}

	// The log must say cause=user, not cause=killed.
	logPath := filepath.Join(dir, "logs", "launcher-errors.log")
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if !strings.Contains(string(logData), "cause=user; signal terminated") {
		t.Fatalf("log after SIGTERM = %s, want cause=user", logData)
	}

	// Now SIGKILL a new instance: the marker must have no exit_cause,
	// and the next start must report it as unclean.
	cmd2 := exec.Command(binary, "--data-root", dir)
	cmd2.Env = append(os.Environ(), "AGENTB_CONFIG=", "AGENTB_UPDATE_SOURCE_URL=")
	if err := cmd2.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	if err := cmd2.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd2.Wait()

	// The marker must not have exit_cause after a kill.
	data2, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("read marker after kill: %v", err)
	}
	if strings.Contains(string(data2), `"exit_cause"`) {
		t.Fatalf("marker after SIGKILL = %s, want no exit_cause", data2)
	}

	// Restart: the next start must observe the unclean end and log cause=killed.
	cmd3 := exec.Command(binary, "--data-root", dir)
	cmd3.Env = append(os.Environ(), "AGENTB_CONFIG=", "AGENTB_UPDATE_SOURCE_URL=")
	if err := cmd3.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	_ = cmd3.Process.Signal(syscall.SIGTERM)
	_ = cmd3.Wait()

	logData2, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log after restart: %v", err)
	}
	if !strings.Contains(string(logData2), "cause=killed; previous run") {
		t.Fatalf("log after restart observed unclean = %s, want cause=killed; previous run", logData2)
	}
}