//go:build !windows

package hostplatform

import (
	"os/exec"
	"syscall"
)

const (
	Desktop         = false
	ShellFolderHint = "Use cd to change folders. "
	BrowserHint     = ""
	ScriptLanguage  = "sh"
)

func DefaultCommand() []string {
	return []string{"/bin/sh", "-c"}
}

func PrepareCommand(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func KillCommandGroup(pid int) { _ = syscall.Kill(-pid, syscall.SIGKILL) }
