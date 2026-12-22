//go:build windows

package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/windows"
)

const maxLeaseRecord = 256 << 10

// A lease record names one temporary change (a folder's access entry or a Git
// safe.directory entry) for as long as it is in force, so the next start can
// undo what a process that died left behind.
type leaseRecord struct {
	PID     uint32
	Created int64
	Kind    string
	Path    string
}

var leases struct {
	sync.Mutex
	directory string
}

func processCreated(pid uint32) int64 {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(handle)
	var code uint32
	var created, exited, kernel, user windows.Filetime
	if windows.GetExitCodeProcess(handle, &code) != nil || code != 259 || windows.GetProcessTimes(handle, &created, &exited, &kernel, &user) != nil {
		return 0
	}
	return created.Nanoseconds()
}

// recordLease is written before the change it names. A record that cannot be
// written is logged and never blocks the call.
func recordLease(kind, path string) func() {
	leases.Lock()
	directory := leases.directory
	leases.Unlock()
	if directory == "" {
		return func() {}
	}
	pid := windows.GetCurrentProcessId()
	record := leaseRecord{pid, processCreated(pid), kind, path}
	data, err := json.Marshal(record)
	sum := sha256.Sum256(data)
	name := filepath.Join(directory, hex.EncodeToString(sum[:12])+".json")
	if err == nil {
		err = os.MkdirAll(directory, 0o700)
	}
	if err == nil {
		err = os.WriteFile(name, data, 0o600)
	}
	if err != nil {
		log.Printf("runner lease record failed: kind=%s class=%T", kind, err)
	}
	return func() { _ = os.Remove(name) }
}

// RecoverLeases keeps this process's lease records in directory and undoes the
// ones left there by processes that are no longer running.
func RecoverLeases(directory string) {
	leases.Lock()
	leases.directory = directory
	leases.Unlock()
	recoverLeases(directory, serviceSID)
}

func recoverLeases(directory string, identity func() (*windows.SID, error)) {
	entries, _ := os.ReadDir(directory)
	undone, kept := 0, 0
	for _, entry := range entries {
		name := filepath.Join(directory, entry.Name())
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxLeaseRecord || !strings.HasSuffix(name, ".json") {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		var record leaseRecord
		if json.Unmarshal(data, &record) != nil || record.Path == "" {
			_ = os.Remove(name) // a crash during the write: nothing was changed yet
			continue
		}
		if created := processCreated(record.PID); created != 0 && created == record.Created {
			continue
		}
		switch record.Kind {
		case "folder":
			var sid *windows.SID
			if sid, err = identity(); err == nil {
				err = revokeFolder(record.Path, sid)
			}
			if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
				err = nil
			}
		case "git":
			err = removeSafeDirectory(record.Path)
		}
		if err != nil {
			kept++
			log.Printf("runner lease recovery failed: kind=%s class=%T", record.Kind, err)
			continue
		}
		_ = os.Remove(name)
		undone++
	}
	if undone+kept > 0 {
		log.Printf("runner lease recovery: undone=%d kept=%d", undone, kept)
	}
}

func removeSafeDirectory(path string) error {
	_, err := gitConfig("--fixed-value", "--unset-all", "safe.directory", path)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 5 { // no such entry
		return nil
	}
	return err
}
