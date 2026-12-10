//go:build !windows

package tools

import "os/exec"

// The Windows host owns descendants through a job handle. Without that handle,
// preserve the existing managed-process lifetime until the captured pipe closes.
type managedCommandTree struct{}

func startManagedCommand(cmd *exec.Cmd) (*managedCommandTree, error) {
	return nil, cmd.Start()
}

func (*managedCommandTree) active() bool { return false }
func (*managedCommandTree) stop()        {}
