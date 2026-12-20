//go:build !windows

package runner

import "errors"

func ServiceMain(owner, home string) error {
	return errors.New("runner service requires Windows")
}
