//go:build windows

package runner

import (
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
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
	return svc.Run(ServiceName, serviceHandler{owner: owner, home: home})
}
