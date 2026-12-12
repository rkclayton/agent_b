package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"harness/internal/config"
)

func RunOperatorHook(ctx context.Context, cfg config.Shell, command string, input []byte, stdout, stderr io.Writer) (int, error) {
	if len(cfg.Command) == 0 {
		return -1, errors.New("shell command is not configured")
	}
	cmd := exec.Command(cfg.Command[0], append(append([]string(nil), cfg.Command[1:]...), command)...)
	setupProcess(cmd)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), stdout, stderr
	if err := cmd.Start(); err != nil {
		return -1, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if exit, ok := err.(*exec.ExitError); ok {
			return exit.ExitCode(), nil
		}
		return 0, err
	case <-ctx.Done():
		killProcessTree(cmd.Process.Pid)
		<-done
		return -1, ctx.Err()
	}
}

var (
	ErrServiceCredentialRejected = errors.New("service-account credential rejected")
	ErrServiceAccountLocked      = errors.New("service account locked out")
)

type runningShellProcess interface {
	Wait() (int, error)
	KillTree()
}

type interactiveShellProcess interface{ WriteInput([]byte) error }

type execShellProcess struct {
	cmd     *exec.Cmd
	input   io.WriteCloser
	tree    *managedCommandTree
	capture *commandCapture
}

func startHarnessProcess(executable string, argv []string, workspace string, output *lockedBuffer) (runningShellProcess, error) {
	return startHarnessProcessWithInput(executable, argv, workspace, nil, output)
}

func gitNoninteractiveEnv(environment []string) []string {
	return append(environment, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=false")
}

func startHarnessProcessWithInput(executable string, argv []string, workspace string, input []byte, output *lockedBuffer) (runningShellProcess, error) {
	cmd := exec.Command(executable, argv...)
	cmd.Env = gitNoninteractiveEnv(childCommandEnvironment(append(os.Environ(), output.loginEnv...), output.childEnv))
	cmd.Dir = workspace
	setupProcess(cmd)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	return startCapturedCommand(cmd, nil, output)
}

func startHarnessBackgroundProcess(executable string, argv []string, workspace string, output *lockedBuffer) (runningShellProcess, error) {
	cmd := exec.Command(executable, argv...)
	cmd.Env = gitNoninteractiveEnv(childCommandEnvironment(os.Environ(), output.childEnv))
	cmd.Dir = workspace
	setupProcess(cmd)
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	proc, err := startCapturedCommand(cmd, input, output)
	if err != nil {
		_ = input.Close()
	}
	return proc, err
}

const inheritedOutputNotice = "A background process kept the output pipe open."
const outputDrainTime = 500 * time.Millisecond

type commandCapture struct {
	pipe   *os.File
	output *lockedBuffer
	done   chan error
}

func copyServiceOutput(output io.Writer, input io.Reader) error {
	_, err := io.Copy(output, input)
	return err
}

func captureCommandOutput(reader *os.File, output *lockedBuffer) *commandCapture {
	capture := &commandCapture{pipe: reader, output: output, done: make(chan error, 1)}
	go func() {
		err := copyServiceOutput(output, reader)
		capture.done <- err
	}()
	return capture
}

// After the direct child exits, drain its final bytes. A descendant may still
// own a write handle. Closing our read end also releases the copying goroutine.
func (c *commandCapture) finish() error {
	defer c.pipe.Close()
	timer := time.NewTimer(outputDrainTime)
	defer timer.Stop()
	select {
	case err := <-c.done:
		return err
	case <-timer.C:
		_ = c.pipe.Close()
		err := <-c.done
		if err != nil && !errors.Is(err, os.ErrClosed) {
			return err
		}
		c.output.inheritedOutput = true
		_, err = io.WriteString(c.output, "\n"+inheritedOutputNotice+"\n")
		return err
	}
}

func startCapturedCommand(cmd *exec.Cmd, input io.WriteCloser, output *lockedBuffer) (runningShellProcess, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer writer.Close()
	cmd.Stdout, cmd.Stderr = writer, writer
	// A descendant may inherit stdin as well.
	cmd.WaitDelay = outputDrainTime
	var tree *managedCommandTree
	if input != nil {
		tree, err = startManagedCommand(cmd)
	} else {
		err = cmd.Start()
	}
	if err != nil {
		reader.Close()
		return nil, err
	}
	return &execShellProcess{cmd: cmd, input: input, tree: tree, capture: captureCommandOutput(reader, output)}, nil
}

func (p *execShellProcess) Wait() (int, error) {
	err := p.cmd.Wait()
	var captureErr error
	if p.input != nil && p.tree == nil {
		captureErr = <-p.capture.done
		_ = p.capture.pipe.Close()
	} else {
		captureErr = p.capture.finish()
	}
	if captureErr != nil {
		return 0, captureErr
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	if err == nil {
		return 0, nil
	}
	if exit, ok := err.(*exec.ExitError); ok {
		return exit.ExitCode(), nil
	}
	return 0, err
}

func (p *execShellProcess) managedTree() *managedCommandTree { return p.tree }
func (p *execShellProcess) KillTree() {
	if p.tree != nil {
		p.tree.stop()
		return
	}
	killProcessTree(p.cmd.Process.Pid)
}
func (p *execShellProcess) PID() int { return p.cmd.Process.Pid }
func (p *execShellProcess) WriteInput(value []byte) error {
	if p.input == nil {
		return errors.New("process input is closed")
	}
	_, err := p.input.Write(value)
	return err
}

type serviceProcessStarter func(string, []string, string, []string, config.ShellServiceAccount, []byte, *lockedBuffer) (runningShellProcess, error)
type serviceProcessInputStarter func(string, []string, string, []string, config.ShellServiceAccount, []byte, []byte, *lockedBuffer) (runningShellProcess, error)

type serviceSpawnError struct {
	kind string
	err  error
}

func (e *serviceSpawnError) Error() string {
	if e.err == nil {
		return e.kind
	}
	return fmt.Sprintf("%s: %v", e.kind, e.err)
}

func (e *serviceSpawnError) Unwrap() error { return e.err }

func serviceSpawnReason(err error) string {
	if typed, ok := err.(*serviceSpawnError); ok {
		return typed.Error()
	}
	return fmt.Sprintf("service-account process API error: %v", err)
}
