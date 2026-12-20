//go:build windows

package runner

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"os"
	"unsafe"
)

type serviceHandler struct {
	owner string
	home  string
}

func (handler serviceHandler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	log, err := eventlog.Open(ServiceName)
	if err != nil {
		return false, 1
	}
	defer log.Close()
	listener, err := listen(PipeName, handler.owner)
	if err != nil {
		return false, 2
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() { done <- Serve(listener, handler.owner, handler.home, log) }()
	current := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- current
	for {
		select {
		case <-done:
			return false, 3
		case request := <-requests:
			switch request.Cmd {
			case svc.Interrogate:
				status <- current
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				_ = listener.Close()
				return false, 0
			}
		}
	}
}

func ServiceMain(owner, home string) error {
	// Hold this job until process exit so an abrupt SCM stop cannot leave
	// descendants of any of the chat tool registries behind.
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return err
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		windows.CloseHandle(job)
		return err
	}
	for _, name := range []string{"HOME", "USERPROFILE", "TEMP", "TMP"} {
		if err := os.Setenv(name, home); err != nil {
			return err
		}
	}
	_ = os.Setenv("GIT_TERMINAL_PROMPT", "0")
	_ = os.Setenv("GCM_INTERACTIVE", "false")
	return svc.Run(ServiceName, serviceHandler{owner: owner, home: home})
}
