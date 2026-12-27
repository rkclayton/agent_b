package hostplatform

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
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
	return startManagedCommand(cmd, false)
}

// StartOwnedCommand assigns the child to a job before it can start descendants.
// The job ends when this process dies, even if normal cleanup cannot run.
func StartOwnedCommand(cmd *exec.Cmd) (*ManagedCommandTree, error) {
	return startManagedCommand(cmd, true)
}

func startManagedCommand(cmd *exec.Cmd, killOnClose bool) (*ManagedCommandTree, error) {
	job, err := newCommandJob(killOnClose)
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

func newCommandJob(killOnClose bool) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil || !killOnClose {
		return job, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("set process job lifetime: %w", err)
	}
	return job, nil
}

// OwnWebViewProcess adopts only a WebView2 browser launched by this host.
// Browsers already shared by a different host are left to that host.
func OwnWebViewProcess(pid uint32) (*ManagedCommandTree, error) {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(process)
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	children := make(map[uint32][]uint32)
	owned := false
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "msedgewebview2.exe") {
			continue
		}
		if entry.ProcessID == pid {
			owned = entry.ParentProcessID == windows.GetCurrentProcessId()
		}
		children[entry.ParentProcessID] = append(children[entry.ParentProcessID], entry.ProcessID)
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	if !owned {
		return nil, errors.New("WebView2 browser belongs to another host")
	}
	job, err := newCommandJob(true)
	if err != nil {
		return nil, err
	}
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	tree := &ManagedCommandTree{job: job}
	var childErrors error
	queue := children[pid]
	for len(queue) != 0 {
		child := queue[0]
		queue = append(queue[1:], children[child]...)
		handle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, child)
		if err == nil {
			err = windows.AssignProcessToJobObject(job, handle)
			windows.CloseHandle(handle)
		}
		if err != nil && !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			childErrors = errors.Join(childErrors, err)
		}
	}
	return tree, childErrors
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
