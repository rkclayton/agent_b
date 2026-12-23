//go:build darwin

package modelinstall

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"sync"
	"syscall"
)

// Only child processes started by this installer are adopted. The process
// object remains valid through Wait, even if the numerical PID is reused.
type darwinInstalledProcess struct {
	path    string
	args    []string
	process *managedProcess
}

var darwinInstalled struct {
	sync.Mutex
	children map[int]darwinInstalledProcess
}

func startDetached(path string, args []string, dir string) (int, error) {
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid, done := cmd.Process.Pid, make(chan struct{})
	process := &managedProcess{exited: func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}, stop: func() error {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
		<-done
		return nil
	}}
	darwinInstalled.Lock()
	if darwinInstalled.children == nil {
		darwinInstalled.children = make(map[int]darwinInstalledProcess)
	}
	darwinInstalled.children[pid] = darwinInstalledProcess{path, slices.Clone(args), process}
	darwinInstalled.Unlock()
	go func() {
		_ = cmd.Wait()
		close(done)
		darwinInstalled.Lock()
		delete(darwinInstalled.children, pid)
		darwinInstalled.Unlock()
	}()
	return pid, nil
}

func claimInstalled(pid int, s Spec) (*managedProcess, error) {
	darwinInstalled.Lock()
	defer darwinInstalled.Unlock()
	child, ok := darwinInstalled.children[pid]
	if !ok || child.path != s.Executable || !insideRoot(s.Root, s.Executable) || !slices.Equal(child.args, s.Args) {
		return nil, errors.New("installed process ownership could not be proved")
	}
	return child.process, nil
}

func findInstalled(s Spec) (*managedProcess, error) {
	darwinInstalled.Lock()
	defer darwinInstalled.Unlock()
	for _, child := range darwinInstalled.children {
		if insideRoot(s.Root, s.Executable) && child.path == s.Executable && slices.Equal(child.args, s.Args) && !child.process.exited() {
			return child.process, nil
		}
	}
	return nil, nil
}
