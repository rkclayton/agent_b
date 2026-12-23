//go:build !windows

package hostplatform

import "os/exec"

// The Windows host owns descendants through a job handle. Without that handle,
// preserve the existing managed-process lifetime until the captured pipe closes.
type ManagedCommandTree struct{}

func StartManagedCommand(cmd *exec.Cmd) (*ManagedCommandTree, error) {
	return nil, cmd.Start()
}

func (*ManagedCommandTree) Active() bool { return false }
func (*ManagedCommandTree) Stop()        {}
