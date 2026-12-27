//go:build windows

package runner

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/eventlog"
)

var impersonatePipe = windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")

func authenticate(conn net.Conn, expected string) error {
	handle, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return errors.New("pipe handle unavailable")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	result, _, err := impersonatePipe.Call(handle.Fd())
	if result == 0 {
		return err
	}
	defer func() {
		if windows.RevertToSelf() != nil {
			os.Exit(1)
		}
	}()
	var token windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &token); err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	if user.User.Sid.String() != expected {
		return errors.New("unexpected pipe caller")
	}
	return nil
}

func listen(pipeName, owner string) (net.Listener, error) {
	sid, err := windows.StringToSid(owner)
	if err != nil {
		return nil, err
	}
	serviceUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(pipeName, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;" + serviceUser.User.Sid.String() + ")(A;;GRGW;;;" + sid.String() + ")",
	})
}

// Serve accepts only the configured local user. A connection owns its child
// tree, including descendants, until completion or disconnection.
func Serve(listener net.Listener, owner, home string, log *eventlog.Log) error {
	slots := make(chan struct{}, 32)
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				defer conn.Close()
				serveCommand(conn, owner, home, log)
			}()
		default:
			conn.Close()
		}
	}
}

type replyWriter struct {
	conn    net.Conn
	mu      sync.Mutex
	encoder *json.Encoder
}

func (w *replyWriter) send(reply Reply) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	reply.Version = ProtocolVersion
	_ = w.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return w.encoder.Encode(reply)
}

func (w *replyWriter) Write(data []byte) (int, error) {
	for offset := 0; offset < len(data); {
		end := min(offset+maxOutputBytes, len(data))
		if err := w.send(Reply{Output: data[offset:end]}); err != nil {
			return offset, err
		}
		offset = end
	}
	return len(data), nil
}

func serveCommand(conn net.Conn, owner, home string, log *eventlog.Log) {
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var request Request
	inputStream := bufio.NewReader(conn)
	if err := readCommandRequest(inputStream, &request); err != nil {
		return
	}
	if err := authenticate(conn, owner); err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	writer := &replyWriter{conn: conn, encoder: json.NewEncoder(conn)}
	fail := func(err error) { _ = writer.send(Reply{Done: true, ExitCode: -1, Error: err.Error()}) }
	if request.Version != ProtocolVersion {
		fail(errors.New("runner protocol mismatch"))
		return
	}
	if request.ToolSession != nil {
		serveTools(conn, inputStream, request, owner, log)
		return
	}
	if request.Executable == "" {
		_ = writer.send(Reply{Done: true})
		return
	}
	if !filepath.IsAbs(request.Executable) || !filepath.IsAbs(request.Directory) {
		fail(errors.New("runner requires absolute executable and working folder"))
		return
	}
	start := time.Now()
	exitCode := -1
	defer func() {
		if log != nil {
			_ = log.Info(1, fmt.Sprintf("chat=%s tool=%s command=%s %q exit=%d duration_ms=%d user=%s", request.Chat, request.Tool, request.Executable, request.Arguments, exitCode, time.Since(start).Milliseconds(), owner))
		}
	}()
	cmd := exec.Command(request.Executable, request.Arguments...)
	cmd.Dir = request.Directory
	cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "WINDIR=" + os.Getenv("WINDIR"), "PATH=" + os.Getenv("PATH"), "HOME=" + home, "USERPROFILE=" + home, "TEMP=" + home, "TMP=" + home, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=false"}
	var input io.WriteCloser
	if request.Interactive {
		var err error
		input, err = cmd.StdinPipe()
		if err != nil {
			fail(err)
			return
		}
		defer input.Close()
	} else {
		cmd.Stdin = strings.NewReader(string(request.Input))
	}
	cmd.Stdout, cmd.Stderr = writer, writer
	cmd.WaitDelay = 500 * time.Millisecond
	closeJob, err := startJob(cmd)
	if err != nil {
		fail(err)
		return
	}
	var once sync.Once
	stop := func() { once.Do(closeJob) }
	defer stop()
	if err := writer.send(Reply{Started: true}); err != nil {
		return
	}
	go func() {
		if input != nil {
			_, _ = io.Copy(input, inputStream)
			_ = input.Close()
			stop()
			return
		}
		// The client closes its connection for Stop or when the harness exits.
		var b [1]byte
		_, _ = inputStream.Read(b[:])
		stop()
	}()
	err = cmd.Wait()
	if exit, ok := err.(*exec.ExitError); ok {
		exitCode = exit.ExitCode()
	} else if err == nil {
		exitCode = 0
	} else {
		fail(err)
		return
	}
	_ = writer.send(Reply{Done: true, ExitCode: exitCode})
}

// The JSON request is one line. Its delimiter is not part of the child input.
func readCommandRequest(reader *bufio.Reader, request *Request) error {
	var payload []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		if len(payload)+len(fragment) > maxRequestBytes {
			return errors.New("runner request too large")
		}
		payload = append(payload, fragment...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return err
		}
		return json.Unmarshal(payload, request)
	}
}
