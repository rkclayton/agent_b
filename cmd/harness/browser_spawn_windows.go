//go:build windows

package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"harness/internal/hostplatform"
)

const (
	detachedProcess = 0x00000008
	createNoWindow  = 0x08000000
)

func startBrowserDetached(executable string, args []string, cwd string) (int, error) {
	cmd := exec.Command(executable, args...)
	cmd.Dir = cwd
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | createNoWindow | detachedProcess, HideWindow: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	if err := cmd.Process.Release(); err != nil {
		return 0, err
	}
	return pid, nil
}

func startBrowserOwned(executable string, args []string, cwd string) (int, func(), error) {
	cmd := exec.Command(executable, append([]string{"--edge-skip-compat-layer-relaunch", "--do-not-de-elevate"}, args...)...)
	cmd.Dir = cwd
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow, HideWindow: true}
	tree, err := hostplatform.StartOwnedCommand(cmd)
	if err != nil {
		return 0, nil, err
	}
	pid := cmd.Process.Pid
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer tree.Stop()
		if err := cmd.Wait(); err != nil {
			log.Printf("workspace browser process: %v", err)
		}
	}()
	return pid, func() { tree.Stop(); <-done }, nil
}

// startBrowserPiped gives Edge the two pipe ends it needs and nothing else.
func startBrowserPiped(executable, profile, cwd string) (int, *browserPipe, error) {
	commands, input, err := os.Pipe()
	if err != nil {
		return 0, nil, err
	}
	defer commands.Close()
	output, replies, err := os.Pipe()
	if err != nil {
		input.Close()
		return 0, nil, err
	}
	defer replies.Close()
	handles := []syscall.Handle{syscall.Handle(commands.Fd()), syscall.Handle(replies.Fd())}
	for _, handle := range handles {
		if err == nil {
			err = syscall.SetHandleInformation(handle, syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT)
		}
	}
	args := keptBrowserArgs(fmt.Sprintf("%d,%d", handles[0], handles[1]), profile)
	cmd := exec.Command(executable, append([]string{"--edge-skip-compat-layer-relaunch", "--do-not-de-elevate"}, args...)...)
	cmd.Dir = cwd
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | createNoWindow | detachedProcess, HideWindow: true, AdditionalInheritedHandles: handles}
	var tree *hostplatform.ManagedCommandTree
	if err == nil {
		tree, err = hostplatform.StartOwnedCommand(cmd)
	}
	if err != nil {
		input.Close()
		output.Close()
		return 0, nil, err
	}
	pid := cmd.Process.Pid
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := cmd.Wait(); err != nil {
			log.Printf("browser pipe process: %v", err)
		}
	}()
	stop := func() {
		// Allow Edge to write its cookies before ending any remaining descendants.
		timer := time.NewTimer(browserCloseGrace)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
		tree.Stop()
	}
	return pid, newBrowserPipe(input, output, stop), nil
}

func killBrowserProcess(pid int) {
	cmd := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow, HideWindow: true}
	_ = cmd.Run()
}
