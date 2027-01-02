package tools

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"harness/internal/config"
	"harness/internal/hostplatform"
	"harness/internal/session"
)

type outputObserverKey struct{}

// WithOutputObserver adds a live-only shell output observer. The runner uses it
// for the status strip; tool results and their durable journal shape are unchanged.
func WithOutputObserver(ctx context.Context, observer func(string)) context.Context {
	if observer == nil {
		return ctx
	}
	return context.WithValue(ctx, outputObserverKey{}, observer)
}

// ForwardOutput delivers a remote runner line to the existing live observer.
func ForwardOutput(ctx context.Context, line string) {
	if observer := outputObserver(ctx); observer != nil {
		observer(line)
	}
}

func outputObserver(ctx context.Context) func(string) {
	observer, _ := ctx.Value(outputObserverKey{}).(func(string))
	return observer
}

// Shell executes commands without a workspace jail or OS containment. The workspace is
// only its initial working directory; identity, approval, timeout, and deny-list
// controls do not make it workspace-confined.
type Shell struct {
	mu              sync.RWMutex
	cfg             config.Shell
	workspace       string
	fileCoordinator *FileCoordinator
}

func NewShell(cfg config.Shell) *Shell { return &Shell{cfg: cfg} }

const commandFolderDescription = "Each new command starts in the current chat folder. Prefer relative paths."

func (*Shell) Name() string { return "shell" }
func (s *Shell) Description() string {
	cfg := s.config()
	// the description names the dialect the command actually runs in.
	syntax := shellHostFor(cfg).Dialect()
	description := "Run one command for its immediate result. Use executable with arguments for a native program, command for shell syntax, and process for work you need to wait on. " + hostplatform.ShellFolderHint + commandFolderDescription + " "
	description += "For reading, searching or listing files, use read_file, search or list_dir. Use run_script for multiline source. Use working_directory for an executable's one-time folder override. " + syntax
	description += hostplatform.BrowserHint
	return description
}
func (s *Shell) Schema() map[string]any {
	cfg := s.config()
	properties := map[string]any{
		"command":      map[string]any{"description": "Command text to execute in the working folder.", "type": "string"},
		"timeout_s":    map[string]any{"description": "Execution time limit in seconds; omit for the configured command timeout.", "type": "integer", "default": cfg.TimeoutS, "maximum": cfg.MaxTimeoutS},
		"deliverables": deliverablesSchema(), "purpose": purposeSchema(), "intent": commandIntentSchema()}
	addDirectLaunchSchema(properties)
	return map[string]any{"type": "object", "properties": properties}
}

const MaxDeclaredDeliverables = 16

// purposeSchema is the optional sentence the command confirmation shows as
// "Agent says:". The tool never reads it; a call without it runs the same.
func purposeSchema() map[string]any {
	return map[string]any{"type": "string", "maxLength": 300, "description": "One sentence saying why this is needed"}
}

func deliverablesSchema() map[string]any {
	return map[string]any{"type": "array", "maxItems": MaxDeclaredDeliverables, "items": map[string]any{"type": "string", "maxLength": 1024}, "description": "Finished outputs created or changed by this call, relative to the chat folder"}
}

func commandTimeout(value any, cfg config.Shell) int {
	timeout := number(value, cfg.TimeoutS)
	if timeout <= 0 {
		timeout = cfg.TimeoutS
	}
	return min(timeout, cfg.MaxTimeoutS)
}

func (s *Shell) Call(ctx context.Context, item *session.Session, args map[string]any) (string, error) {
	detail := s.CallDetailed(ctx, item, args)
	return detail.Content, detail.Err
}

func (s *Shell) CallDetailed(ctx context.Context, item *session.Session, args map[string]any) CallDetail {
	return s.call(ctx, item, args, false)
}

// CallAsOperator is intentionally absent from the Tool interface and schema.
// Only the dispatcher invokes it after a separate, unconditional approval.
func (s *Shell) CallAsOperator(ctx context.Context, item *session.Session, args map[string]any) (string, error) {
	detail := s.call(ctx, item, args, true)
	return detail.Content, detail.Err
}

func (s *Shell) CallAsOperatorDetailed(ctx context.Context, item *session.Session, args map[string]any) CallDetail {
	return s.call(ctx, item, args, true)
}

func (s *Shell) call(ctx context.Context, item *session.Session, args map[string]any, forceOperator bool) (detail CallDetail) {
	cfg := s.config()
	window := toolWindow(item)
	cfg.MaxOutputLinesHead = config.ContextToolLimit(cfg.MaxOutputLinesHead, 60, window)
	cfg.MaxOutputLinesTail = config.ContextToolLimit(cfg.MaxOutputLinesTail, 40, window)
	launch, launchErr := parseDirectLaunch(args)
	if launchErr != nil {
		return CallDetail{Err: declareCause(launchErr, FailureInvalidArgs)}
	}
	if launch != nil {
		return s.callDirect(ctx, item, args, cfg, launch, forceOperator)
	}
	command, ok := args["command"].(string)
	if !ok || strings.TrimSpace(command) == "" {
		return CallDetail{Err: failuref(FailureInvalidArgs, "command is required; pass a nonempty command")}
	}
	if denied := deniedCommand(command, cfg.Deny); denied != "" {
		return CallDetail{Err: failuref(FailureDenied, "command blocked by deny list entry %q", denied)}
	}
	timeout := commandTimeout(args["timeout_s"], cfg)
	// PowerShell 7 when the host has it, else 5.1 with the model's
	// top-level chain operators rewritten, so `a && b` works either way.
	host := shellHostFor(cfg)
	executed := shellCommandForHost(host, command)
	if executed != command {
		// The user's log shows what the interpreter was actually given,
		// not only what the model wrote (cold review).
		log.Printf("shell rewrote the model's chain operators for PowerShell 5.1: as run: %q", executed)
	}
	if host.Version != "" && strings.EqualFold(cfg.Command[len(cfg.Command)-1], "-Command") {
		executed = powerShellUTF8Output + executed
	}
	argv := append(append([]string(nil), cfg.Command[1:]...), executed)
	output := newLockedBuffer(ctx)
	var process runningShellProcess
	var err error
	outside := outsideCommandDecision(command, item, cfg.TrustedFolders)
	if !forceOperator && outside.card != "" {
		return CallDetail{Content: "command was not started: " + outside.card, OperatorOverrideReason: outside.card, Metadata: outsideMetadata(outside.folders, true)}
	}
	workspace, _ := item.WorkspaceLocation()
	if err := confirmOperatorExecution(ctx, cfg, item, OperatorInvocation{Tool: "shell", Workspace: workspace, Executable: host.Executable, Arguments: argv, Args: args}); err != nil {
		return CallDetail{Err: declareCause(err, FailureDenied)}
	}
	changes := beginCommandChanges(ctx, workspace, command, args)
	output.compound = compoundCommand(command, host.Version != "", false)
	process, err = startHarnessProcess(host.Executable, argv, workspace, output)
	if err != nil {
		detail = CallDetail{Err: declareCause(err, FailureInternal), Metadata: mergeCommandOutcome(nil, CommandOutcome{State: "launch_failed"})}
		annotateCommandOutcome(&detail, item, args, command, workspace, commandExecutionScope(workspace, host.Executable, commandActor()), nil)
		return CallDetail{Err: detail.Err, Metadata: detail.Metadata}
	}
	detail = waitShellProcess(ctx, process, timeout, cfg, output)
	annotateCommandOutcome(&detail, item, args, command, workspace, commandExecutionScope(workspace, host.Executable, commandActor()), nil)
	if executed != command {
		detail.Metadata["executed_command"] = executed
	}
	changes.finish(ctx, detail)
	return powerShellTextWriteNotice(host, command, detail)
}

func (s *Shell) callDirect(ctx context.Context, item *session.Session, args map[string]any, cfg config.Shell, launch *directLaunch, operator bool) (detail CallDetail) {
	_, outside, err := launch.prepare(ctx, item, cfg, args, operator)
	if err != nil {
		return CallDetail{Err: declareCause(err, FailureInvalidArgs)}
	}
	if outside.card != "" {
		return CallDetail{Content: "command was not started: " + outside.card, OperatorOverrideReason: outside.card, Metadata: outsideMetadata(outside.folders, true)}
	}
	if err := confirmOperatorExecution(ctx, cfg, item, OperatorInvocation{Tool: "shell", Workspace: launch.directory, Executable: launch.resolved, Arguments: launch.arguments, Args: args}); err != nil {
		return CallDetail{Err: declareCause(err, FailureDenied)}
	}
	command := DirectCommandText(args)
	output := newLockedBuffer(ctx)
	output.childEnv = launch.environment
	changes := beginCommandChanges(ctx, launch.directory, command, args)
	var process runningShellProcess
	process, err = startHarnessProcess(launch.resolved, launch.arguments, launch.directory, output)
	if err != nil {
		detail = CallDetail{Err: declareCause(err, FailureInternal), Metadata: mergeCommandOutcome(nil, CommandOutcome{State: "launch_failed"})}
	} else {
		detail = waitShellProcess(ctx, process, commandTimeout(args["timeout_s"], cfg), cfg, output)
	}
	annotateCommandOutcome(&detail, item, args, command, launch.directory, commandExecutionScope(launch.directory, launch.resolved, commandActor()), launch)
	detail.Metadata["working_directory"] = launch.directory
	detail.Metadata["resolved_executable"] = launch.resolved
	if detail.Err != nil && ctx.Err() == nil {
		detail.Err = declareCause(fmt.Errorf("%w\nWorking directory: %s", detail.Err, launch.directory), FailureInternal)
	}
	if detail.Err == nil {
		detail.Content += "\nWorking directory: " + launch.directory
	}
	changes.finish(ctx, detail)
	return CallDetail{Content: detail.Content, Err: detail.Err, Metadata: detail.Metadata, OperatorOverrideReason: detail.OperatorOverrideReason}
}

// deniedCommand matches entries only at shell command positions. Separators in
// quoted arguments are data, and words in options never become commands.
func deniedCommand(source string, entries []string) string {
	for _, segment := range commandSegments(source) {
		words := strings.Fields(segment)
		if len(words) == 0 {
			continue
		}
		command := strings.Trim(words[0], "\"'")
		command = strings.TrimSuffix(strings.ToLower(command), ".exe")
		for _, entry := range entries {
			want := strings.Fields(strings.TrimSpace(entry))
			if len(want) == 0 || command != strings.TrimSuffix(strings.ToLower(strings.Trim(want[0], "\"'")), ".exe") || len(words) < len(want) {
				continue
			}
			matched := true
			for index := 1; index < len(want); index++ {
				if !strings.EqualFold(strings.Trim(words[index], "\"'"), strings.Trim(want[index], "\"'")) {
					matched = false
					break
				}
			}
			if matched {
				return entry
			}
		}
	}
	return ""
}

func commandSegments(source string) []string {
	segments, start := []string{}, 0
	var quote rune
	for index, char := range source {
		if quote != 0 {
			if char == quote {
				quote = 0
			}
			continue
		}
		if char == '\'' || char == '"' || char == '`' {
			quote = char
			continue
		}
		if char == ';' || char == '|' || char == '&' || char == '\n' || char == '\r' {
			segments = append(segments, strings.TrimSpace(source[start:index]))
			start = index + 1
		}
	}
	segments = append(segments, strings.TrimSpace(source[start:]))
	return segments
}

func outsideMetadata(folders []string, boundary bool) map[string]any {
	if len(folders) == 0 {
		return nil
	}
	return map[string]any{"outside_folders": folders, "outside_folder_card": boundary}
}

func waitShellProcess(ctx context.Context, process runningShellProcess, timeout int, cfg config.Shell, output *lockedBuffer) (detail CallDetail) {
	type waitResult struct {
		code int
		err  error
	}
	started := time.Now()
	outcome := CommandOutcome{State: "exited", Purpose: "execution"}
	defer func() {
		outcome.ElapsedMS = time.Since(started).Milliseconds()
		outcome.Compound = output.compound
		detail.Metadata = mergeCommandOutcome(detail.Metadata, outcome)
		identifyExecution(&detail, ExecutionUser)
	}()
	done := make(chan waitResult, 1)
	go func() {
		code, err := process.Wait()
		done <- waitResult{code: code, err: err}
	}()
	timer := time.NewTimer(time.Duration(timeout) * time.Second)
	defer timer.Stop()
	var result waitResult
	select {
	case <-output.limitReached:
		process.KillTree()
		result = <-done
		outcome.State = "interrupted"
	case <-ctx.Done():
		process.KillTree()
		result = <-done
		outcome.State = "cancelled"
		if result.err == nil {
			commandExit(&outcome, result.code)
		}
		return CallDetail{Err: declareCause(ctx.Err(), FailureInternal)}
	case <-timer.C:
		process.KillTree()
		result = <-done
		outcome.State = "timed_out"
		if result.err == nil {
			commandExit(&outcome, result.code)
		}
		partial := shellOutput(cleanConsoleOutput(output.chatOutput(ctx)), cfg, output)
		if partial != "" {
			return CallDetail{Err: failuref(FailureTimeout, "timed out after %ds; partial output:\n%s", timeout, partial)}
		}
		return CallDetail{Err: failuref(FailureTimeout, "timed out after %ds; partial output:", timeout)}
	case result = <-done:
	}
	if result.err == nil {
		commandExit(&outcome, result.code)
	} else {
		outcome.State = "unknown"
	}
	select {
	case <-output.limitReached:
		outcome.State = "interrupted"
		output.mu.Lock()
		observed := output.total
		output.mu.Unlock()
		partial := shellOutput(cleanConsoleOutput(output.chatOutput(ctx)), cfg, output)
		return CallDetail{Err: failuref(FailureTooLarge, "command output exceeded %d bytes (%d observed); partial output:\n%s", shellOutputStopBytes, observed, partial), Metadata: map[string]any{"reason": "output_limit", "limit_bytes": shellOutputStopBytes, "observed_bytes": observed}}
	default:
	}
	if result.err != nil {
		return CallDetail{Err: declareCause(result.err, FailureInternal)}
	}
	raw := output.chatOutput(ctx)
	body := shellOutput(cleanConsoleOutput(raw), cfg, output)
	metadata := map[string]any{"raw_output": cutOutput(raw, cfg.MaxOutputLinesHead, cfg.MaxOutputLinesTail)}
	if result.code != 0 {
		content := fmt.Sprintf("exit=%d", result.code)
		if body != "" {
			content += "\n" + body
		}
		if strings.Contains(body, "fatal: could not read ") && strings.Contains(body, "terminal prompts disabled") {
			content += "\ngit needs a sign-in on this computer: sign in once from your own terminal"
		}
		lower := strings.ToLower(body)
		if strings.Contains(lower, "is not recognized as the name of a cmdlet") || strings.Contains(lower, "command not found") {
			metadata["execution_reason"] = "command_missing"
			return CallDetail{Err: failuref(FailureNotFound, "command was not found in the effective command environment\n%s", content), Metadata: metadata}
		}
		return CallDetail{Err: failuref(FailureExitNonzero, "command failed\n%s", content), Metadata: metadata}
	}
	if body == "" {
		return CallDetail{Content: "exit=0, no output", Metadata: metadata}
	}
	return CallDetail{Content: "exit=0\n" + body, Metadata: metadata}
}

// cleanConsoleOutput removes terminal control sequences and repairs invalid
// encoding before output enters model context. The unmodified stream is kept
// separately in tool-result metadata for the durable journal.
func cleanConsoleOutput(value string) string {
	value = strings.ToValidUTF8(value, "�")
	var out strings.Builder
	for i := 0; i < len(value); {
		if value[i] != 0x1b {
			out.WriteByte(value[i])
			i++
			continue
		}
		i++
		if i >= len(value) {
			break
		}
		switch value[i] {
		case '[': // CSI: parameters/intermediates followed by a final byte.
			i++
			for i < len(value) {
				b := value[i]
				i++
				if b >= 0x40 && b <= 0x7e {
					break
				}
			}
		case ']': // OSC: terminated by BEL or ST.
			i++
			for i < len(value) {
				if value[i] == 0x07 {
					i++
					break
				}
				if value[i] == 0x1b && i+1 < len(value) && value[i+1] == '\\' {
					i += 2
					break
				}
				i++
			}
		default:
			i++
		}
	}
	return out.String()
}

func (b *lockedBuffer) chatOutput(ctx context.Context) string {
	save, ok := ctx.Value(outputSaverKey{}).(func(string) (string, error))
	if ok {
		b.mu.Lock()
		full := b.b.String()
		b.mu.Unlock()
		if visible := OutputText(full, save); visible != full {
			return visible
		}
	}
	return b.String()
}

type lockedBuffer struct {
	limitReached    chan struct{}
	inheritedOutput bool // written before Wait returns
	childEnv        map[string]string
	mu              sync.Mutex
	b               bytes.Buffer
	ring            []byte
	start           int
	size            int
	total           int64
	partial         string
	observer        func(string)
	capture         bool
	compound        bool
}

const shellCaptureHalfBytes = 512 << 10
const shellOutputStopBytes = 16 << 20

func newLockedBuffer(ctx context.Context) *lockedBuffer {
	return &lockedBuffer{observer: outputObserver(ctx), capture: true, limitReached: make(chan struct{})}
}
func newProcessWindow(size int) *lockedBuffer { return &lockedBuffer{ring: make([]byte, size)} }

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	n, err := len(p), error(nil)
	if b.limitReached != nil && b.total <= shellOutputStopBytes && b.total+int64(len(p)) > shellOutputStopBytes {
		close(b.limitReached)
	}
	if b.limitReached != nil && b.total > shellOutputStopBytes {
		b.total += int64(len(p))
		b.mu.Unlock()
		return n, nil
	}
	window := p
	if b.capture {
		// Keep the bounded stream intact until it can be classified.
		_, err = b.b.Write(window[:min(len(window), shellOutputStopBytes-b.b.Len())])
		window = nil
	} else if len(b.ring) == 0 {
		_, err = b.b.Write(p)
		window = nil
	}
	if len(b.ring) > 0 {
		for _, value := range window {
			if b.size < len(b.ring) {
				b.ring[(b.start+b.size)%len(b.ring)] = value
				b.size++
			} else {
				b.ring[b.start] = value
				b.start = (b.start + 1) % len(b.ring)
			}
		}
	}
	b.total += int64(len(p))
	observer := b.observer
	line := ""
	if observer != nil {
		chunk := strings.ReplaceAll(strings.ToValidUTF8(string(p), "�"), "\r", "")
		parts := strings.Split(b.partial+chunk, "\n")
		b.partial = parts[len(parts)-1]
		if len(b.partial) > 512 {
			b.partial = b.partial[len(b.partial)-512:]
		}
		for index := len(parts) - 1; index >= 0; index-- {
			if candidate := strings.TrimSpace(parts[index]); candidate != "" {
				line = candidate
				break
			}
		}
		if len(line) > 240 {
			line = line[len(line)-240:]
		}
	}
	b.mu.Unlock()
	if line != "" {
		observer(line)
	}
	return n, err
}
func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.ring) != 0 {
		return string(b.ringBytes())
	}
	value := b.b.String()
	if b.capture && len(value) > 2*shellCaptureHalfBytes {
		omitted := b.total - 2*shellCaptureHalfBytes
		return value[:shellCaptureHalfBytes] + fmt.Sprintf("\n[output capture limit %d bytes; %d bytes retained, %d omitted]\n", 2*shellCaptureHalfBytes, 2*shellCaptureHalfBytes, omitted) + value[len(value)-shellCaptureHalfBytes:]
	}
	return value
}
func (b *lockedBuffer) ringBytes() []byte {
	out := make([]byte, b.size)
	first := copy(out, b.ring[b.start:min(b.start+b.size, len(b.ring))])
	copy(out[first:], b.ring[:b.size-first])
	return out
}
func (b *lockedBuffer) Read(offset int64) (string, int64, int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	base := b.total - int64(b.size)
	if offset < base {
		offset = base
	}
	if offset > b.total {
		offset = b.total
	}
	all := b.ringBytes()
	return string(all[offset-base:]), offset, b.total
}
func cutOutput(value string, head, tail int) string {
	value = strings.TrimRight(normalizeLF(value), "\n")
	if value == "" {
		return ""
	}
	lines := strings.Split(value, "\n")
	if len(lines) <= head+tail {
		return value
	}
	omitted := len(lines) - head - tail
	kept := append([]string(nil), lines[:head]...)
	kept = append(kept, fmt.Sprintf("[… %d lines omitted …]", omitted))
	kept = append(kept, lines[len(lines)-tail:]...)
	return strings.Join(kept, "\n")
}

func shellOutput(value string, cfg config.Shell, buffer *lockedBuffer) string {
	result := cutOutput(value, cfg.MaxOutputLinesHead, cfg.MaxOutputLinesTail)
	if strings.Contains(result, "[… ") && strings.Contains(result, "lines omitted …]") && result != strings.TrimRight(normalizeLF(value), "\n") {
		result += fmt.Sprintf("\n[returned first %d and last %d lines; save full output to a file on a safe-to-repeat run]", cfg.MaxOutputLinesHead, cfg.MaxOutputLinesTail)
	}
	buffer.mu.Lock()
	omitted := buffer.total - int64(min(2*shellCaptureHalfBytes, buffer.b.Len()+buffer.size))
	buffer.mu.Unlock()
	if buffer.capture && omitted > 0 {
		detail := fmt.Sprintf("output capture limit %d bytes; %d bytes omitted", 2*shellCaptureHalfBytes, omitted)
		result = strings.TrimSpace("[" + detail + "]\n" + result)
	}
	return result
}
