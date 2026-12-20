//go:build windows

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"syscall"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func servicePID() (uint32, error) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(manager)
	name, _ := windows.UTF16PtrFromString(ServiceName)
	handle, err := windows.OpenService(manager, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(handle)
	service := mgr.Service{Handle: handle}
	status, err := service.Query()
	if err != nil {
		return 0, err
	}
	if status.State != svc.Running || status.ProcessId == 0 {
		return 0, errors.New("runner service is not running")
	}
	return status.ProcessId, nil
}

func openPipe(ctx context.Context, pipeName string) (windows.Handle, error) {
	path, _ := windows.UTF16PtrFromString(pipeName)
	deadline := time.Now().Add(2 * time.Second)
	for {
		handle, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if err != windows.ERROR_PIPE_BUSY || time.Now().After(deadline) {
			return handle, err
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func connect(ctx context.Context) (io.ReadWriteCloser, error) {
	pid, err := servicePID()
	if err != nil {
		return nil, err
	}
	handle, err := openPipe(ctx, PipeName)
	if err != nil {
		return nil, err
	}
	var actual uint32
	if err := windows.GetNamedPipeServerProcessId(handle, &actual); err != nil || actual != pid {
		windows.CloseHandle(handle)
		return nil, errors.New("runner pipe is not owned by the service")
	}
	pipe, err := winio.MakeOpenFile(syscall.Handle(handle))
	if err != nil {
		windows.CloseHandle(handle)
	}
	return pipe, err
}

// Start opens a connection owned by the process. Closing it kills the service's
// job even if the harness exits unexpectedly.
func Start(ctx context.Context, request Request, output io.Writer) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pipe, err := connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("Contained unavailable: %w", err)
	}
	p, err := startOnPipe(ctx, pipe, request, output)
	if err != nil {
		_ = pipe.Close()
	}
	return p, err
}

func startOnPipe(ctx context.Context, pipe io.ReadWriteCloser, request Request, output io.Writer) (*Process, error) {
	stop := context.AfterFunc(ctx, func() { _ = pipe.Close() })
	defer stop()
	request.Version = ProtocolVersion
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	if len(payload) >= maxRequestBytes {
		return nil, errors.New("runner request too large")
	}
	if _, err := pipe.Write(append(payload, '\n')); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(pipe)
	p := &Process{pipe: pipe, done: make(chan struct{})}
	for {
		reply, err := readReply(decoder, output)
		if err != nil {
			return nil, err
		}
		if reply.Started || reply.Done {
			go p.read(decoder, output, reply)
			return p, nil
		}
	}
}

type Process struct {
	pipe io.ReadWriteCloser
	done chan struct{}
	exit int
	err  error
}

func readReply(decoder *json.Decoder, output io.Writer) (Reply, error) {
	var reply Reply
	if err := decoder.Decode(&reply); err != nil {
		return reply, err
	}
	if reply.Version != ProtocolVersion {
		return reply, errors.New("runner protocol mismatch")
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	if len(reply.Output) > 0 {
		if _, err := output.Write(reply.Output); err != nil {
			return reply, err
		}
	}
	return reply, nil
}

func (p *Process) read(decoder *json.Decoder, output io.Writer, reply Reply) {
	defer close(p.done)
	defer p.pipe.Close()
	for !reply.Done {
		var err error
		reply, err = readReply(decoder, output)
		if err != nil {
			p.exit, p.err = -1, err
			return
		}
	}
	p.exit = reply.ExitCode
}

func (p *Process) Wait() (int, error) {
	<-p.done
	return p.exit, p.err
}
func (p *Process) KillTree() { _ = p.pipe.Close() }
func (p *Process) WriteInput(data []byte) error {
	_, err := p.pipe.Write(data)
	return err
}

func Run(ctx context.Context, request Request, output io.Writer) (int, error) {
	p, err := Start(ctx, request, output)
	if err != nil {
		return -1, err
	}
	stop := context.AfterFunc(ctx, p.KillTree)
	defer stop()
	exit, err := p.Wait()
	if ctx.Err() != nil {
		return -1, ctx.Err()
	}
	return exit, err
}
