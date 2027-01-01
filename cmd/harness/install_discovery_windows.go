package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Use the image path and creation time from one handle. A name in the
// snapshot or the data directory is never enough to select a process.
func installedImage(pid int, root string) (runMarker, bool) {
	if pid <= 0 || pid == os.Getpid() {
		return runMarker{}, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return runMarker{}, false
	}
	defer windows.CloseHandle(h)
	var image [32768]uint16
	size := uint32(len(image))
	if windows.QueryFullProcessImageName(h, 0, &image[0], &size) != nil {
		return runMarker{}, false
	}
	dir := filepath.Dir(windows.UTF16ToString(image[:size]))
	if !strings.EqualFold(dir, root) && !strings.EqualFold(canonicalApplicationRoot(dir), root) {
		return runMarker{}, false
	}
	var creation, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &creation, &exit, &kernel, &user) != nil {
		return runMarker{}, false
	}
	return runMarker{PID: pid, Created: creation.Nanoseconds(), Application: root}, true
}

func installedImages(application string) ([]runMarker, error) {
	root := canonicalApplicationRoot(application)
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var matches []runMarker
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if m, ok := installedImage(int(entry.ProcessID), root); ok {
			matches = append(matches, m)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return matches, nil
}

func installedMarker(application, data string) ([]runMarker, error) {
	encoded, err := readMarker(filepath.Join(data, "agent_b-run.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m runMarker
	if json.Unmarshal(encoded, &m) != nil || m.PID <= 0 || m.Created == 0 || m.Application == "" || !processRunning(m.PID, m.Created) {
		return nil, nil
	}
	root := canonicalApplicationRoot(application)
	if !strings.EqualFold(root, canonicalApplicationRoot(m.Application)) {
		return nil, nil
	}
	current, ok := installedImage(m.PID, root)
	if !ok || current.Created != m.Created {
		return nil, nil
	}
	return []runMarker{current}, nil
}

func stopNativeInstalledProcess(application, data string, log *installLog) (bool, error) {
	matches, err := installedImages(application)
	if err != nil {
		log.printf("STOP DISCOVERY: process list unavailable (%v), checking run marker", err)
		matches, err = installedMarker(application, data)
		if err != nil {
			return false, err
		}
	}
	return stopInstalledImages(matches, log)
}

func stopInstalledImages(matches []runMarker, log *installLog) (bool, error) {
	type target struct {
		marker         runMarker
		event, process windows.Handle
	}
	var targets []target
	defer func() {
		for _, t := range targets {
			windows.CloseHandle(t.event)
			windows.CloseHandle(t.process)
		}
	}()
	// Find all channels before signalling any of them.
	for _, m := range matches {
		name, err := windows.UTF16PtrFromString(stopEventName(m.Application, m.PID))
		if err != nil {
			return false, err
		}
		event, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
		if err != nil {
			if !processRunning(m.PID, m.Created) {
				continue
			}
			return false, &runningInstallError{m.PID, fmt.Errorf("open scoped event: %w", err)}
		}
		handle, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(m.PID))
		if err != nil {
			windows.CloseHandle(event)
			if !processRunning(m.PID, m.Created) {
				continue
			}
			return false, &runningInstallError{m.PID, fmt.Errorf("open process for wait: %w", err)}
		}
		var created, exit, kernel, user windows.Filetime
		if err = windows.GetProcessTimes(handle, &created, &exit, &kernel, &user); err != nil || created.Nanoseconds() != m.Created {
			windows.CloseHandle(handle)
			windows.CloseHandle(event)
			if err != nil {
				return false, &runningInstallError{m.PID, err}
			}
			continue
		}
		targets = append(targets, target{m, event, handle})
	}
	started := time.Now()
	for _, t := range targets {
		if err := windows.SetEvent(t.event); err != nil {
			return false, &runningInstallError{t.marker.PID, fmt.Errorf("signal scoped event: %w", err)}
		}
		log.printf("STOP REQUESTED: Agent_b PID %d through the scoped event", t.marker.PID)
	}
	deadline := started.Add(15 * time.Second)
	for _, t := range targets {
		m := t.marker
		remaining := max(time.Duration(0), time.Until(deadline))
		state, err := windows.WaitForSingleObject(t.process, uint32((remaining+time.Millisecond-1)/time.Millisecond))
		if err != nil {
			return false, &runningInstallError{m.PID, fmt.Errorf("wait for exit: %w", err)}
		}
		if state != windows.WAIT_OBJECT_0 && processRunning(m.PID, m.Created) {
			if err := endNativeInstalledProcess(m, m.Application); err != nil {
				return false, &runningInstallError{m.PID, fmt.Errorf("end after graceful stop: %w", err)}
			}
			log.printf("STOP FORCED: Agent_b PID %d ended after the graceful stop signal; waited %s", m.PID, time.Since(started).Round(time.Millisecond))
		}
		log.printf("STOP COMPLETE: Agent_b PID %d exited; waited %s for its process handle to close", m.PID, time.Since(started).Round(time.Millisecond))
	}
	return len(targets) > 0, nil
}

// Only installer staging files in the application root belong to setup.
// The directory swaps manage their own .installing trees.
func clearInstallRemainders(application string) error {
	entries, err := os.ReadDir(application)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := strings.ToLower(entry.Name())
		if !entry.Type().IsRegular() || (!strings.HasSuffix(name, ".replacing") && !strings.HasSuffix(name, ".installing")) {
			continue
		}
		path := filepath.Join(application, entry.Name())
		if err := whileHeld(func() error {
			err := os.Remove(path)
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}); err != nil {
			return nativeFileFailure{"remove stale installer file", path, err}
		}
	}
	return nil
}
