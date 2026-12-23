package hostplatform

import (
	"fmt"
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Keep ownership of managed descendants when their direct parent finishes.
// A job handle identifies the tree even after its original PID is recycled.
type ManagedCommandTree struct {
	mu  sync.Mutex
	job windows.Handle
}

func (tree *ManagedCommandTree) Active() bool {
	tree.mu.Lock()
	defer tree.mu.Unlock()
	if tree.job == 0 {
		return false
	}
	var stats struct {
		times                             [4]int64
		faults, total, active, terminated uint32
	}
	err := windows.QueryInformationJobObject(tree.job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&stats)), uint32(unsafe.Sizeof(stats)), nil)
	if err != nil || stats.active != 0 {
		return true
	}
	windows.CloseHandle(tree.job)
	tree.job = 0
	return false
}

func (tree *ManagedCommandTree) Stop() {
	tree.mu.Lock()
	defer tree.mu.Unlock()
	if tree.job != 0 {
		windows.TerminateJobObject(tree.job, 1)
		windows.CloseHandle(tree.job)
		tree.job = 0
	}
}

func StartManagedCommand(cmd *exec.Cmd) (*ManagedCommandTree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	// Assign ownership before the first instruction can start a descendant.
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := cmd.Start(); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	err = resumeInJob(cmd, job)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		windows.CloseHandle(job)
		return nil, err
	}
	return &ManagedCommandTree{job: job}, nil
}

func resumeInJob(cmd *exec.Cmd, job windows.Handle) error {
	pid := uint32(cmd.Process.Pid)
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return err
	}
	threads, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(threads)
	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Thread32First(threads, &entry); err == nil; err = windows.Thread32Next(threads, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(thread)
		_, err = windows.ResumeThread(thread)
		return err
	}
	return fmt.Errorf("find managed command thread: %w", err)
}
