// Package testdelivery isolates finished files in test fixtures.
package testdelivery

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"harness/internal/config"
)

// Resolve the existing prefix, including a junction to a home folder.
func physical(path string) string {
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(physical(parent), filepath.Base(path))
}

func inside(root, folder string) bool {
	if runtime.GOOS == "windows" {
		root, folder = strings.ToLower(root), strings.ToLower(folder)
	}
	rel, err := filepath.Rel(root, folder)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func homeFolder(t testing.TB) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(home, "Agent_b")
}

// Guard checks the configuration at delivery time, after settings changes.
// Report the responsible test before a write, even from a runner goroutine.
func Guard(t testing.TB, read func() config.Config) func() config.Config {
	t.Helper()
	home := homeFolder(t)
	root := physical(home)
	exchange := filepath.Join(t.TempDir(), "exchange")
	initial := read().Deliver.ExchangeFolder
	return func() config.Config {
		c := read()
		// Substitute the untouched default on a copy. In particular, building
		// a server for a read-only probe must not change its saved settings.
		if initial == home && c.Deliver.ExchangeFolder == home {
			c.Deliver.ExchangeFolder = exchange
		}
		if folder, err := c.ResolvedExchangeFolder(); err == nil && inside(root, physical(folder)) {
			t.Errorf("%s attempted delivery under the home Agent_b folder", t.Name())
			c.Deliver.Mode = config.DeliverModeChips
		}
		return c
	}
}
