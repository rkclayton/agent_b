//go:build windows

package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"harness/internal/config"
)

func TestAuthenticatedCommand(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	owner := user.User.Sid.String()
	name := fmt.Sprintf(`\\.\pipe\AgentB.Runner.test.%d`, os.Getpid())
	listener, err := listen(name, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dir := t.TempDir()
	go Serve(listener, owner, dir, nil)
	handle, err := openPipe(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	client, err := winio.MakeOpenFile(syscall.Handle(handle))
	if err != nil {
		windows.CloseHandle(handle)
		t.Fatal(err)
	}
	defer client.Close()
	if deadlines, ok := client.(interface{ SetReadDeadline(time.Time) error }); ok {
		_ = deadlines.SetReadDeadline(time.Now().Add(5 * time.Second))
	}
	request := Request{Version: ProtocolVersion, Chat: "test", Tool: "shell", Executable: filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), Arguments: []string{"/d", "/c", "echo runner-marker"}, Directory: dir}
	if err := json.NewEncoder(client).Encode(request); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(client)
	var output bytes.Buffer
	for {
		var reply Reply
		if err := decoder.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		if reply.Error != "" {
			t.Fatal(reply.Error)
		}
		output.Write(reply.Output)
		if reply.Done {
			if reply.ExitCode != 0 || !bytes.Contains(output.Bytes(), []byte("runner-marker")) {
				t.Fatalf("exit %d output %q", reply.ExitCode, output.String())
			}
			break
		}
	}
}

func TestInteractiveCommand(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	owner := user.User.Sid.String()
	name := fmt.Sprintf(`\\.\pipe\AgentB.Runner.interactive.%d`, os.Getpid())
	listener, err := listen(name, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dir := t.TempDir()
	go Serve(listener, owner, dir, nil)
	handle, err := openPipe(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	client, err := winio.MakeOpenFile(syscall.Handle(handle))
	if err != nil {
		windows.CloseHandle(handle)
		t.Fatal(err)
	}
	defer client.Close()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	request := Request{Chat: "test", Tool: "process", Executable: executable, Arguments: []string{"-test.run=^TestInteractiveCommandChild$", "--", "runner-stdin-fixture"}, Directory: dir, Interactive: true}
	var output bytes.Buffer
	p, err := startOnPipe(ctx, client, request, &output)
	if err != nil {
		t.Fatal(err)
	}
	defer p.KillTree()
	stop := context.AfterFunc(ctx, p.KillTree)
	defer stop()
	if err := p.WriteInput([]byte("first 73\n")); err != nil {
		t.Fatal(err)
	}
	if err := p.WriteInput([]byte("show value\n")); err != nil {
		t.Fatal(err)
	}
	exit, err := p.Wait()
	if err != nil || exit != 0 || !bytes.Contains(output.Bytes(), []byte("runner-input-value=73")) {
		t.Fatalf("exit %d error %v output %q", exit, err, output.String())
	}
}

func TestInteractiveCommandChild(t *testing.T) {
	if os.Args[len(os.Args)-1] != "runner-stdin-fixture" {
		return
	}
	input := bufio.NewReader(os.Stdin)
	first, err := input.ReadString('\n')
	if err != nil || first != "first 73\n" {
		t.Fatalf("first input %q, err %v", first, err)
	}
	second, err := input.ReadString('\n')
	if err != nil || second != "show value\n" {
		t.Fatalf("second input %q, err %v", second, err)
	}
	fmt.Println("runner-input-value=73")
}

func TestDisconnectStopsCommand(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf(`\\.\pipe\AgentB.Runner.cancel.%d`, os.Getpid())
	listener, err := listen(name, user.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dir := t.TempDir()
	go Serve(listener, user.User.Sid.String(), dir, nil)
	handle, err := openPipe(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	client, err := winio.MakeOpenFile(syscall.Handle(handle))
	if err != nil {
		windows.CloseHandle(handle)
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request := Request{Chat: "test", Tool: "shell", Executable: filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe"), Arguments: []string{"-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Seconds 45"}, Directory: dir}
	p, err := startOnPipe(ctx, client, request, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	p.KillTree()
	done := make(chan struct{})
	go func() { p.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("disconnect did not return")
	}
}

func TestToolSession(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf(`\\.\pipe\AgentB.Runner.tools.%d`, os.Getpid())
	listener, err := listen(name, user.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dir := t.TempDir()
	go Serve(listener, user.User.Sid.String(), dir, nil)
	handle, err := openPipe(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := winio.MakeOpenFile(syscall.Handle(handle))
	if err != nil {
		windows.CloseHandle(handle)
		t.Fatal(err)
	}
	defer pipe.Close()
	cfg := config.Defaults(dir)
	encoder, decoder := json.NewEncoder(pipe), json.NewDecoder(pipe)
	if err := encoder.Encode(Request{Version: ProtocolVersion, Chat: "test", Directory: dir, ToolSession: &ToolSettings{Run: "r", Shell: cfg.Shell, Tools: cfg.Tools, Enabled: map[string]bool{"write_file": true, "read_file": true, "shell": true, "process": true}}}); err != nil {
		t.Fatal(err)
	}
	var ack Reply
	if err := decoder.Decode(&ack); err != nil || !ack.Started {
		t.Fatalf("handshake: %v %+v", err, ack)
	}
	call := func(name string, args map[string]any) string {
		t.Helper()
		if err := encoder.Encode(ToolRequest{Name: name, Args: args}); err != nil {
			t.Fatal(err)
		}
		var reply toolReply
		for {
			if err := decoder.Decode(&reply); err != nil {
				t.Fatal(err)
			}
			if reply.Progress == "" {
				break
			}
		}
		if !reply.Outcome.OK {
			t.Fatalf("%s: %+v", name, reply.Outcome)
		}
		return reply.Outcome.Content
	}
	call("write_file", map[string]any{"path": "marker.txt", "content": "contained test"})
	if result := call("read_file", map[string]any{"path": "marker.txt"}); !bytes.Contains([]byte(result), []byte("contained test")) {
		t.Fatalf("read: %s", result)
	}
	if result := call("shell", map[string]any{"command": "echo runner-marker"}); !bytes.Contains([]byte(result), []byte("runner-marker")) {
		t.Fatalf("shell: %s", result)
	}
}
