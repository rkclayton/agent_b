//go:build !windows

package hostplatform

import "os"

func AtomicReplace(source, target string) error { return os.Rename(source, target) }
