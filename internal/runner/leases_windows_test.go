//go:build windows

package runner

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// Item 3bs: a crash leaves a folder's access entry and a Git entry behind; the
// next start takes both away and leaves a live process's entries alone.
func TestLeasesOfADeadProcessAreUndone3bs(t *testing.T) {
	folder, live, directory := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	sid, err := windows.StringToSid("S-1-5-80-10001-10002-10003-10004-10005")
	if err != nil {
		t.Fatal(err)
	}
	has := func(path string) bool {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		acl, _, _ := sd.DACL()
		_, found := findGrant(acl, sid)
		return found
	}
	for _, path := range []string{folder, live} {
		if added, err := grantFolder(path, sid); err != nil || !added {
			t.Fatalf("grant: %t %v", added, err)
		}
	}
	_, gitErr := exec.LookPath("git")
	write := func(name string, record leaseRecord) {
		data, _ := json.Marshal(record)
		if err := os.WriteFile(filepath.Join(directory, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	self := windows.GetCurrentProcessId()
	write("dead.json", leaseRecord{self, 1, "folder", folder}) // same PID, another process
	write("gone.json", leaseRecord{self, 1, "folder", filepath.Join(folder, "deleted")})
	write("live.json", leaseRecord{self, processCreated(self), "folder", live})
	if gitErr == nil {
		if _, err := gitConfig("--add", "safe.directory", folder); err != nil {
			t.Fatal(err)
		}
		write("git.json", leaseRecord{self, 1, "git", folder})
	}
	if err := os.WriteFile(filepath.Join(directory, "torn.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	recoverLeases(directory, func() (*windows.SID, error) { return sid, nil })
	if has(folder) || !has(live) {
		t.Fatalf("dead entry present=%t live entry present=%t", has(folder), has(live))
	}
	if gitErr == nil {
		if data, _ := gitConfig("--get-all", "safe.directory"); strings.TrimSpace(string(data)) != "" {
			t.Fatalf("git entry left: %q", data)
		}
	}
	entries, _ := os.ReadDir(directory)
	if len(entries) != 1 || entries[0].Name() != "live.json" {
		t.Fatalf("records left: %v", entries)
	}
}

func TestAFailedRunnerUpdateKeepsTheEarlierOne3bs(t *testing.T) {
	for _, test := range []struct {
		name        string
		missing     bool
		brokenStart bool
		want        string
	}{{"starts", false, false, "new"}, {"does not start", false, true, "old"}, {"cannot be copied", true, false, "old"}} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			source, binary := filepath.Join(dir, "source.exe"), filepath.Join(dir, "runner.exe")
			if !test.missing {
				_ = os.WriteFile(source, []byte("new"), 0o600)
			}
			_ = os.WriteFile(binary, []byte("old"), 0o600)
			running := ""
			err := replaceRunner(source, binary, func() error { running = ""; return nil }, func() error {
				data, _ := os.ReadFile(binary)
				if test.brokenStart && string(data) == "new" {
					return errors.New("did not start")
				}
				running = string(data)
				return nil
			})
			if (err != nil) != (test.want == "old") || running != test.want {
				t.Fatalf("running=%q error=%v", running, err)
			}
			if _, err := os.Stat(binary + ".previous"); !os.IsNotExist(err) {
				t.Fatal("earlier copy left beside the runner")
			}
		})
	}
}
