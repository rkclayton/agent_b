package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCommandReturnsWithInheritedOutput36z(t *testing.T) {
	role := os.Getenv("TEST_PIPE_ROLE_36Z")
	if role == "child" {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(os.Getenv("TEST_PIPE_STOP_36Z")); err == nil {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		_ = os.Chdir(os.TempDir())
		if err := os.WriteFile(os.Getenv("TEST_PIPE_STOP_36Z")+".closed", nil, 0600); err != nil {
			panic(err)
		}
		os.Exit(0)
	}
	if role == "parent" {
		os.Setenv("TEST_PIPE_ROLE_36Z", "child")
		child := exec.Command(os.Args[0], "-test.run=^TestCommandReturnsWithInheritedOutput36z$")
		setupProcess(child)
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			panic(err)
		}
		fmt.Printf("parent finished child=%d\n", child.Process.Pid)
		os.Exit(0)
	}
	dir := t.TempDir()
	stop := filepath.Join(dir, "stop")
	t.Setenv("TEST_PIPE_ROLE_36Z", "parent")
	t.Setenv("TEST_PIPE_STOP_36Z", stop)
	output := newLockedBuffer(context.Background())
	proc, err := startHarnessProcess(os.Args[0], []string{"-test.run=^TestCommandReturnsWithInheritedOutput36z$"}, dir, output)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	code, err := proc.Wait()
	elapsed := time.Since(started)
	if err := os.WriteFile(stop, nil, 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for {
		if _, err := os.Stat(stop + ".closed"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background fixture did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Logf("wait=%v exit=%d output=%q", elapsed, code, output.String())
	if err != nil || code != 0 || elapsed > 3*time.Second || (!strings.Contains(output.String(), "parent finished") || !strings.Contains(output.String(), inheritedOutputNotice)) {
		t.Fatalf("parent completion: %d %v %v", code, err, elapsed)
	}
}
