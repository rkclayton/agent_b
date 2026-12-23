package tools

import (
	"os/exec"

	"harness/internal/hostplatform"
)

func setupProcess(cmd *exec.Cmd) { hostplatform.PrepareCommand(cmd) }

func killProcessTree(pid int) { hostplatform.KillCommandGroup(pid) }

func AtomicReplace(source, target string) error { return hostplatform.AtomicReplace(source, target) }
func interpreterExtensions() []string           { return hostplatform.InterpreterExtensions() }

type managedCommandTree = hostplatform.ManagedCommandTree

func startManagedCommand(cmd *exec.Cmd) (*managedCommandTree, error) {
	return hostplatform.StartManagedCommand(cmd)
}
