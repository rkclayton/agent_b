package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/config"
	"harness/internal/credential"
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

func outputObserver(ctx context.Context) func(string) {
	observer, _ := ctx.Value(outputObserverKey{}).(func(string))
	return observer
}

// Shell executes commands without a workspace jail or OS containment. The workspace is
// only its initial working directory; identity, approval, timeout, and deny-list
// controls do not make it workspace-confined.
type Shell struct {
	mu                sync.RWMutex
	cfg               config.Shell
	operatorCommands  []string
	workspace         string
	fileCoordinator   *FileCoordinator
	credential        shellCredentialReader
	loginVault        *credential.Vault
	startService      serviceProcessStarter
	startServiceInput serviceProcessInputStarter
	identityMu        sync.RWMutex
	identity          ShellIdentityStatus
	identityReporter  func(ShellIdentityStatus)
	// alarmedCondition is the last service-account condition this launch alarmed
	// on, so the same condition is reported once rather than once per trigger
	alarmedCondition atomic.Value
}

func NewShell(cfg config.Shell) *Shell {
	return &Shell{cfg: cfg, startService: startServiceAccountProcess, startServiceInput: startServiceAccountProcessWithInput}
}

const commandFolderDescription = "Each new command starts in the current chat folder. Prefer relative paths."

func (*Shell) Name() string { return "shell" }
func (s *Shell) Description() string {
	cfg, operatorCommands := s.configWithOperatorCommands()
	// the description names the dialect the command actually runs in.
	syntax := shellHostFor(cfg).Dialect()
	description := "Run one command for its immediate result. Use executable with arguments for a native program, command for shell syntax, and process for work you need to wait on. When changing folders use Set-Location (PowerShell syntax, not cmd.exe's `cd /d`). " + commandFolderDescription + " "
	if cfg.ServiceAccount.Enabled && !cfg.OperatorContext {
		description += "Shell has no public network (enforced outside the tool layer); use web_search or fetch_url for public network reads. "
	}
	description += "Use run_script for multiline source. Use working_directory for an executable's one-time folder override. " + syntax
	description += " Run `& $env:AGENTB_EXE browser` with no further arguments to read its page-rendering and driving verbs on demand."
	if cfg.ServiceAccount.Enabled && !cfg.OperatorContext && len(operatorCommands) > 0 {
		description += " Git and other configured commands need one decision per run; expect one prompt, not one per call."
	}
	return description
}
func (s *Shell) Schema() map[string]any {
	cfg := s.config()
	properties := map[string]any{
		"command":   map[string]any{"description": "Command text to execute in the working folder.", "type": "string"},
		"timeout_s": map[string]any{"description": "Execution time limit in seconds; omit for the configured command timeout.", "type": "integer", "default": cfg.TimeoutS, "maximum": cfg.MaxTimeoutS},
		"ssh_login": map[string]any{"type": "object", "description": "Saved password login for an SSH connection the user explicitly requested. The approved destination must match.",
			"properties": map[string]any{"system": map[string]string{"type": "string", "description": "System the user named"}, "name": map[string]string{"type": "string", "description": "Saved password credential name from lookup"}}, "required": []string{"system", "name"}},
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
	defer func() { detail.OperatorContext = cfg.OperatorContext && !forceOperator }()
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
	s.mu.RLock()
	loginVault := s.loginVault
	s.mu.RUnlock()
	if selection, present := args["ssh_login"]; present {
		if item == nil || item.Role != "b" || item.ReadGrant != "" {
			return CallDetail{Err: failuref(FailureDenied, "named SSH login requires the active desktop chat")}
		}
		name, rejected := selectedPasswordLogin(ctx, loginVault, command, selection)
		if rejected != nil {
			return CallDetail{Err: declareCause(rejected.Err, FailureInvalidArgs), Metadata: rejected.Metadata}
		}
		if newLoginCall == nil {
			return CallDetail{Err: failuref(FailureNotFound, "saved SSH password login is unavailable on this platform")}
		}
		ctx = context.WithValue(ctx, selectedSSHLoginKey{}, name)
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
	var usedService bool
	var err error
	outside := outsideCommandDecision(command, item, cfg.TrustedFolders)
	if !forceOperator && outside.trusted && outside.card == "" && outside.missing == "" && cfg.ServiceAccount.Enabled && !cfg.OperatorContext {
		forceOperator = true
	}
	// with no service identity a command naming a path outside the
	// folder raises the same operator decision as read_file, so a file cannot be
	// read around the card.
	if !forceOperator && !cfg.ServiceAccount.Enabled && !cfg.OperatorContext {
		// directory changes and listings run; an existing outside
		// read raises the card; a missing one is a plain error.
		decision := outside
		if decision.card != "" {
			return CallDetail{Content: "command was not started: " + decision.card, OperatorOverrideReason: decision.card, Metadata: outsideMetadata(decision.folders, true)}
		}
	}
	if !forceOperator && cfg.ServiceAccount.Enabled && !cfg.OperatorContext {
		if name := operatorOnlyInterpreter(command, exec.LookPath, operatorHome()); name != "" {
			reason := name + " runs only as you; needs Run as you"
			return CallDetail{Content: reason, OperatorOverrideReason: reason}
		}
	}
	workspace, _ := item.WorkspaceLocation()
	if forceOperator || cfg.OperatorContext || !cfg.ServiceAccount.Enabled {
		if err := confirmOperatorExecution(ctx, cfg, item, OperatorInvocation{
			Tool: "shell", Workspace: workspace, Executable: host.Executable, Arguments: argv, Args: args,
		}); err != nil {
			return CallDetail{Err: declareCause(err, FailureDenied)}
		}
	}
	var login loginCall
	if loginVault != nil && newLoginCall != nil {
		var loginErr error
		loginCtx := ctx
		if DirectSSHCommand(command) {
			loginCtx = context.WithValue(ctx, directSSHKey{}, true)
		}
		login, loginErr = newLoginCall(loginCtx, loginVault, output)
		if loginErr != nil {
			return CallDetail{Err: declareCause(loginErr, FailureInternal)}
		}
		if login != nil {
			output.loginEnv = login.Environment()
			defer func() { login.Close(); detail = login.Result(detail) }()
		}
	}
	changes := beginCommandChanges(ctx, workspace, command, args)
	if login == nil {
		var observed string
		observed, output.steps = prepareCommandSteps(command, host.Version != "", observesPowerShellCommand(cfg.Command), false)
		if observed != command {
			argv[len(argv)-1] = powerShellUTF8Output + observed
		}
	}
	if forceOperator {
		process, err = startHarnessProcess(host.Executable, argv, workspace, output)
	} else {
		process, usedService, err = s.start(cfg, workspace, argv, output)
	}
	if err != nil {
		var required *operatorOverrideRequired
		if errors.As(err, &required) {
			return CallDetail{
				Content:                "service-account shell was not started: " + required.reason,
				OperatorOverrideReason: required.reason,
				Metadata:               outsideMetadata(outside.folders, false),
			}
		}
		detail = CallDetail{Err: declareCause(err, FailureInternal), Metadata: mergeCommandOutcome(nil, CommandOutcome{State: "launch_failed"})}
		annotateCommandOutcome(&detail, item, args, command, workspace, commandExecutionScope(workspace, host.Executable, commandActor(cfg, forceOperator, usedService)), nil)
		return CallDetail{Err: detail.Err, Metadata: detail.Metadata}
	}
	if login != nil {
		if p, ok := process.(interface{ PID() int }); ok {
			login.Arm(p.PID())
		}
	}
	detail = waitShellProcess(ctx, process, usedService, timeout, cfg, output)
	annotateCommandOutcome(&detail, item, args, command, workspace, commandExecutionScope(workspace, host.Executable, commandActor(cfg, forceOperator, usedService)), nil)
	changes.finish(ctx, detail)
	return powerShellTextWriteNotice(host, command, detail)
}

func (s *Shell) callDirect(ctx context.Context, item *session.Session, args map[string]any, cfg config.Shell, launch *directLaunch, operator bool) (detail CallDetail) {
	operator, outside, err := launch.prepare(ctx, item, cfg, args, operator)
	if err != nil {
		return CallDetail{Err: declareCause(err, FailureInvalidArgs)}
	}
	if outside.card != "" {
		return CallDetail{Content: "command was not started: " + outside.card, OperatorOverrideReason: outside.card, Metadata: outsideMetadata(outside.folders, true)}
	}
	if !operator && cfg.ServiceAccount.Enabled && !cfg.OperatorContext {
		if reason := s.directOperatorReason(launch); reason != "" {
			return CallDetail{Content: reason, OperatorOverrideReason: reason}
		}
	}
	if operator || cfg.OperatorContext || !cfg.ServiceAccount.Enabled {
		if err := confirmOperatorExecution(ctx, cfg, item, OperatorInvocation{
			Tool: "shell", Workspace: launch.directory, Executable: launch.resolved, Arguments: launch.arguments, Args: args,
		}); err != nil {
			return CallDetail{Err: declareCause(err, FailureDenied)}
		}
	}
	command := DirectCommandText(args)
	output := newLockedBuffer(ctx)
	output.childEnv = launch.environment
	restore, restoring := ctx.Value(reviewRestoreKey{}).(reviewRestore)
	if restoring {
		if !reviewRestoreHasNoFilters(ctx, launch) {
			return CallDetail{Err: failuref(FailureDenied, "protected worktree change was not approved for this call: Git filters could run another program")}
		}
		output.childEnv = map[string]string{"GIT_INDEX_FILE": restore.index, "GIT_ALLOW_PROTOCOL": "", "GIT_NO_LAZY_FETCH": "1"}
	}
	changes := beginCommandChanges(ctx, launch.directory, command, args)
	if restoring {
		if ctx.Err() != nil || !restore.current() {
			return CallDetail{Err: failuref(FailureDenied, "protected worktree change was not approved for this call: the file or index changed")}
		}
	}
	var process runningShellProcess
	var usedService bool
	if operator {
		process, err = startHarnessProcess(launch.resolved, launch.arguments, launch.directory, output)
	} else {
		process, usedService, err = s.startExecutable(cfg, launch.resolved, launch.directory, launch.arguments, output)
	}
	if err != nil {
		var required *operatorOverrideRequired
		if errors.As(err, &required) {
			return CallDetail{Content: "service-account executable was not started: " + required.reason, OperatorOverrideReason: required.reason}
		}
		detail = CallDetail{Err: declareCause(err, FailureInternal), Metadata: mergeCommandOutcome(nil, CommandOutcome{State: "launch_failed"})}
	} else {
		detail = waitShellProcess(ctx, process, usedService, commandTimeout(args["timeout_s"], cfg), cfg, output)
	}
	annotateCommandOutcome(&detail, item, args, command, launch.directory, commandExecutionScope(launch.directory, launch.resolved, commandActor(cfg, operator, usedService)), launch)
	detail.Metadata["working_directory"] = launch.directory
	detail.Metadata["resolved_executable"] = launch.resolved
	if detail.Err != nil && ctx.Err() == nil {
		detail.Err = declareCause(fmt.Errorf("%w\nWorking directory: %s", detail.Err, launch.directory), FailureInternal)
	}
	if detail.Err == nil {
		detail.Content += "\nWorking directory: " + launch.directory
	}
	changes.finish(ctx, detail)
	return CallDetail{Content: detail.Content, Err: detail.Err, Metadata: detail.Metadata, OperatorOverrideReason: detail.OperatorOverrideReason, OperatorContext: cfg.OperatorContext && !operator}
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

func waitShellProcess(ctx context.Context, process runningShellProcess, usedService bool, timeout int, cfg config.Shell, output *lockedBuffer) (detail CallDetail) {
	type waitResult struct {
		code int
		err  error
	}
	started := time.Now()
	outcome := CommandOutcome{State: "exited", Purpose: "execution"}
	defer func() {
		outcome.ElapsedMS = time.Since(started).Milliseconds()
		outcome.Steps = output.commandSteps(outcome)
		detail.Metadata = mergeCommandOutcome(detail.Metadata, outcome)
		identifyExecution(&detail, launchedIdentity(cfg, usedService))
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
		partial := shellOutput(cleanConsoleOutput(output.String()), cfg, output)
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
		partial := shellOutput(cleanConsoleOutput(output.String()), cfg, output)
		return CallDetail{Err: failuref(FailureTooLarge, "command output exceeded %d bytes (%d observed); partial output:\n%s", shellOutputStopBytes, observed, partial), Metadata: map[string]any{"reason": "output_limit", "limit_bytes": shellOutputStopBytes, "observed_bytes": observed}}
	default:
	}
	if result.err != nil {
		return CallDetail{Err: declareCause(result.err, FailureInternal)}
	}
	raw := output.String()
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
		if usedService {
			if reason := serviceBoundaryReason(body); reason != "" {
				return CallDetail{Content: content, OperatorOverrideReason: reason, Metadata: metadata}
			}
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

type lockedBuffer struct {
	limitReached    chan struct{}
	inheritedOutput bool // written before Wait returns
	loginEnv        []string
	childEnv        map[string]string
	loginSecrets    []string
	mu              sync.Mutex
	b               bytes.Buffer
	ring            []byte
	start           int
	size            int
	total           int64
	partial         string
	observer        func(string)
	capture         bool
	steps           *commandStepCapture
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
	if b.steps != nil {
		p = b.steps.consume(p)
	}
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
		head := min(len(window), max(0, shellCaptureHalfBytes-b.b.Len()))
		_, _ = b.b.Write(window[:head])
		window = window[head:]
		if len(window) > 0 && len(b.ring) == 0 {
			b.ring = make([]byte, shellCaptureHalfBytes)
		}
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
	// No live output after a login is released: a remote server may reflect it,
	// including across writes. The final bounded output is scrubbed before use.
	if len(b.loginSecrets) > 0 {
		observer = nil
	}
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
	if len(b.ring) == 0 {
		value := b.b.String()
		for _, secret := range b.loginSecrets {
			value = strings.ReplaceAll(value, secret, "[redacted]")
		}
		return value
	}
	value := string(b.ringBytes())
	if b.capture {
		head := b.b.String()
		if omitted := b.total - int64(b.b.Len()+b.size); omitted > 0 {
			if len(b.loginSecrets) > 0 {
				return ""
			}
			// Keep a truncation marker on its own line so reported line
			// windows can never join fragments into an apparent whole line.
			value = fmt.Sprintf("\n[output capture limit %d bytes; %d bytes retained, %d omitted]\n", 2*shellCaptureHalfBytes, b.b.Len()+b.size, omitted) + value
		}
		value = head + value
	}
	for _, secret := range b.loginSecrets {
		value = strings.ReplaceAll(value, secret, "[redacted]")
	}
	if !b.capture && len(b.loginEnv) > 0 && b.total > int64(b.size) {
		value = fmt.Sprintf("[... %d output bytes omitted at the 1 MiB capture bound ...]\n", b.total-int64(b.size)) + value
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
	omitted := buffer.total - int64(buffer.b.Len()+buffer.size)
	login := len(buffer.loginSecrets) > 0
	buffer.mu.Unlock()
	if buffer.capture && omitted > 0 {
		detail := fmt.Sprintf("output capture limit %d bytes; %d bytes omitted", 2*shellCaptureHalfBytes, omitted)
		if login {
			detail += "; captured output withheld after sign-in"
		}
		result = strings.TrimSpace("[" + detail + "]\n" + result)
	}
	return result
}
