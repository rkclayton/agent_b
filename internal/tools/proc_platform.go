package tools

import (
	"os/exec"

	"harness/internal/hostplatform"
)

func setupProcess(cmd *exec.Cmd) { hostplatform.PrepareCommand(cmd) }

func killProcessTree(pid int) { hostplatform.KillCommandGroup(pid) }
