//go:build linux || darwin

package main

import (
	"harness/internal/hostplatform"
	"os"
)

func startBrowserDetached(executable string, args []string, cwd string) (int, error) {
	return hostplatform.StartBrowserProcess(executable, args, cwd, nil, nil)
}
func startBrowserOwned(executable string, args []string, cwd string) (int, func(), error) {
	pid, err := startBrowserDetached(executable, args, cwd)
	return pid, func() { killBrowserProcess(pid) }, err
}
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
	args := keptBrowserArgs("", profile)
	diagnostic := &hostplatform.BrowserStartupDiagnostic{}
	pid, err := hostplatform.StartBrowserProcess(executable, args, cwd, []*os.File{commands, replies}, diagnostic)
	if err != nil {
		input.Close()
		output.Close()
		return 0, nil, err
	}
	pipe := newBrowserPipe(input, output, nil)
	pipe.startupFailure = diagnostic.Failure
	return pid, pipe, nil
}
func killBrowserProcess(pid int) { hostplatform.KillCommandGroup(pid) }
