//go:build linux

package modelinstall

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

func startDetached(path string, args []string, dir string) (int, error) {
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	go func() { _ = cmd.Wait() }()
	return pid, nil
}

func claimInstalled(pid int, s Spec) (*managedProcess, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, err
	}
	actual, e1 := os.Stat(filepath.Join("/proc", strconv.Itoa(pid), "exe"))
	expected, e2 := os.Stat(s.Executable)
	if !insideRoot(s.Root, s.Executable) || e1 != nil || e2 != nil || !os.SameFile(actual, expected) {
		unix.Close(fd)
		return nil, errors.New("installed executable ownership could not be proved")
	}
	if len(s.Args) > 0 && !installedArgumentsMatch(pid, s.Args) {
		unix.Close(fd)
		return nil, errors.New("installed process arguments could not be proved")
	}
	done := false
	release := func() {
		if !done {
			unix.Close(fd)
			done = true
		}
	}
	exited := func() bool {
		if done {
			return true
		}
		p := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, _ := unix.Poll(p, 0)
		if n > 0 {
			release()
		}
		return done
	}
	return &managedProcess{exited: exited, release: release, stop: func() error {
		if exited() {
			return nil
		}
		if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil {
			return err
		}
		p := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(p, 10000)
		if err != nil {
			return err
		}
		if n == 0 {
			return errors.New("model process did not exit")
		}
		release()
		return nil
	}}, nil
}

func findInstalled(s Spec) (*managedProcess, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		if !installedArgumentsMatch(pid, s.Args) {
			continue
		}
		p, err := claimInstalled(pid, s)
		if err == nil {
			return p, nil
		}
	}
	return nil, nil
}

func installedArgumentsMatch(pid int, expected []string) bool {
	body, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return false
	}
	args := strings.Split(strings.TrimSuffix(string(body), "\x00"), "\x00")
	return len(args) > 1 && slices.Equal(args[1:], expected)
}
