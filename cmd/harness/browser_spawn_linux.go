package main

import (
	"harness/internal/hostplatform"
	"os"
)

func startBrowserDetached(executable string, args []string, cwd string) (int, error) {
	return hostplatform.StartBrowserProcess(executable, args, cwd, nil)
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
	pid, err := hostplatform.StartBrowserProcess(executable, args, cwd, []*os.File{commands, replies})
	if err != nil {
		input.Close()
		output.Close()
		return 0, nil, err
	}
	return pid, newBrowserPipe(input, output), nil
}
func killBrowserProcess(pid int) { hostplatform.KillCommandGroup(pid) }
