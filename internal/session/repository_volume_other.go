//go:build !windows

package session

import "strings"

func localCheckoutVolume(path string) bool {
	return !strings.HasPrefix(path, "//") && !strings.HasPrefix(path, `\\`)
}
