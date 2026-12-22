//go:build windows

package runner

import (
	"errors"
	"os/exec"
	"strings"
	"sync"

	"harness/internal/quietproc"
)

type gitLease struct {
	refs   int
	added  bool
	forget func()
}

var gitLeases = struct {
	sync.Mutex
	paths map[string]*gitLease
}{paths: map[string]*gitLease{}}

func gitConfig(args ...string) ([]byte, error) {
	return quietproc.Quiet(exec.Command("git", append([]string{"config", "--global"}, args...)...)).Output()
}

// SafeDirectory gives Git the exact approved folder for the duration of its
// use. Existing user-owned entries are preserved.
func safeDirectory(path string) (func() error, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return func() error { return nil }, nil
	}
	gitLeases.Lock()
	defer gitLeases.Unlock()
	lease := gitLeases.paths[path]
	if lease == nil {
		data, err := gitConfig("--get-all", "safe.directory")
		var exit *exec.ExitError
		if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
			return nil, err
		}
		present := false
		for _, line := range strings.Split(string(data), "\n") {
			if strings.TrimSuffix(line, "\r") == path {
				present = true
				break
			}
		}
		forget := func() {}
		if !present {
			forget = recordLease("git", path)
			if _, err := gitConfig("--add", "safe.directory", path); err != nil {
				forget()
				return nil, err
			}
		}
		lease = &gitLease{added: !present, forget: forget}
		gitLeases.paths[path] = lease
	}
	lease.refs++
	var once sync.Once
	var releaseErr error
	return func() error {
		once.Do(func() {
			gitLeases.Lock()
			defer gitLeases.Unlock()
			lease.refs--
			if lease.refs == 0 {
				if lease.added {
					releaseErr = removeSafeDirectory(path)
				}
				if releaseErr == nil {
					lease.forget()
				}
				delete(gitLeases.paths, path)
			}
		})
		return releaseErr
	}, nil
}
