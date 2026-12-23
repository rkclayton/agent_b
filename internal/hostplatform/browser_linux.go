package hostplatform

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

const SupportsKeptBrowser = true

func ProcessCreated(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	content, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	end := strings.LastIndexByte(string(content), ')')
	if end < 0 {
		return 0
	}
	fields := strings.Fields(string(content[end+1:]))
	if len(fields) < 20 || fields[0] == "Z" || fields[0] == "X" {
		return 0
	}
	created, _ := strconv.ParseInt(fields[19], 10, 64)
	return created
}
func ProcessRunning(pid int, created int64) bool {
	observed := ProcessCreated(pid)
	return observed != 0 && (created == 0 || observed == created)
}
func StartBrowserProcess(executable string, args []string, cwd string, extra []*os.File, stderr io.Writer) (int, error) {
	cmd := exec.Command(executable, args...)
	cmd.Dir = cwd
	cmd.ExtraFiles = extra
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	go func() { _ = cmd.Wait() }()
	return pid, nil
}

// BrowserStartupDiagnostic retains a fixed failure class, never browser output.
// A small trailing window permits a diagnostic split across two writes.
type BrowserStartupDiagnostic struct {
	mu      sync.Mutex
	tail    string
	failure string
}

func (d *BrowserStartupDiagnostic) Write(data []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	text := strings.ToLower(d.tail + string(data))
	switch {
	case strings.Contains(text, "no usable sandbox"), strings.Contains(text, "namespace sandbox"), strings.Contains(text, "running as root without --no-sandbox"), strings.Contains(text, "setuid sandbox"):
		d.failure = "Chromium sandbox unavailable; configure the browser's sandbox on this host"
	case strings.Contains(text, "error while loading shared libraries"):
		d.failure = "Chromium shared libraries missing; install the browser dependencies"
	case strings.Contains(text, "remote debugging pipe file descriptors"):
		d.failure = "Chromium debugging pipe descriptors unavailable"
	case strings.Contains(text, "process singleton"), strings.Contains(text, "user data directory is already in use"):
		d.failure = "Chromium profile could not be opened"
	}
	if len(text) > 128 {
		text = text[len(text)-128:]
	}
	d.tail = text
	return len(data), nil
}

func (d *BrowserStartupDiagnostic) Failure() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.failure
}
