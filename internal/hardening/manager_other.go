//go:build !windows

package hardening

import "context"

type unsupportedManager struct{}

func NewNative() Manager { return unsupportedManager{} }
func (unsupportedManager) Status(context.Context, Request) (Status, error) {
	return Status{Supported: false}, nil
}
func (unsupportedManager) Run(context.Context, string, Request) (RunResult, error) {
	return RunResult{}, ErrUnsupported
}

func (unsupportedManager) GrantRepository(context.Context, string, string) error {
	return ErrUnsupported
}
func (unsupportedManager) RevokeRepository(context.Context, string, string) error {
	return ErrUnsupported
}
