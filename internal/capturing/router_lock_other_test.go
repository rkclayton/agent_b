//go:build !windows

package capturing

import (
	"os"
	"sync"
	"testing"
)

func lockRouteCSV(t *testing.T, path string) func() {
	t.Helper()
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	unlock := sync.OnceFunc(func() { _ = os.Remove(path) })
	t.Cleanup(unlock)
	return unlock
}
