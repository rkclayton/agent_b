package hostplatform

import (
	"os/exec"
	"strconv"
	"syscall"

	"harness/internal/quietproc"
)

const (
	Desktop             = true
	SupportsKeptBrowser = true
	ShellFolderHint     = "When changing folders use Set-Location (PowerShell syntax, not cmd.exe's `cd /d`). "
	BrowserHint         = " Run `& $env:AGENTB_EXE browser` with no further arguments to read its page-rendering and driving verbs on demand."
	ScriptLanguage      = "powershell"
)

func DefaultCommand() []string {
	return []string{"powershell", "-NoProfile", "-NonInteractive", "-Command"}
}

func PrepareCommand(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | createNoWindow, HideWindow: true}
}

func KillCommandGroup(pid int) {
	_ = quietproc.Quiet(exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))).Run()
}
