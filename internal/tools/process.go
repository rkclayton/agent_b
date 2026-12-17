package tools

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"harness/internal/session"
)

const processOutputLimit = 1 << 20
const retainedProcessesPerRun = 32

type managedProcess struct {
	id, sessionID, runID, command        string
	purpose, operation, state, stopState string
	retryKey, target, scope, workspace   string
	directVerificationTarget             string
	executionIdentity                    ExecutionIdentity
	verificationSkipped                  bool
	process                              runningShellProcess
	output                               *lockedBuffer
	done                                 chan struct{}
	mu                                   sync.Mutex
	exit                                 int
	err                                  error
	started, ended                       time.Time
}

func (item *managedProcess) treeActive() bool {
	owner, ok := item.process.(interface{ managedTree() *managedCommandTree })
	return ok && owner.managedTree() != nil && owner.managedTree().active()
}

type Process struct {
	shell    *Shell
	mu       sync.Mutex
	items    map[string]*managedProcess
	starting map[string]int
}

func NewProcess(shell *Shell) *Process {
	return &Process{shell: shell, items: map[string]*managedProcess{}, starting: map[string]int{}}
}
func (*Process) Name() string { return "process" }
func (*Process) Description() string {
	return "Start long-running work and use its process ID to read output or send input. wait blocks until exit or its timeout (up to 10 minutes), so it replaces sleep-and-check loops. Use executable with arguments or a shell command. " + commandFolderDescription
}
func (*Process) Schema() map[string]any {
	properties := map[string]any{
		"action":        map[string]any{"description": "Start, list, read, write, wait or kill. Omit action when supplying a command to start.", "type": "string", "enum": []string{"start", "list", "read", "write", "wait", "kill"}},
		"command":       map[string]any{"description": "Command to run for start.", "type": "string"},
		"id":            map[string]any{"description": "Process ID returned by start; required for read, write, wait and kill.", "type": "string"},
		"offset":        map[string]any{"description": "Byte offset in captured output; defaults to zero.", "type": "integer", "minimum": 0},
		"input":         map[string]any{"description": "Text to send to the process's standard input for write.", "type": "string"},
		"timeout_s":     map[string]any{"description": "Seconds to wait for exit, up to 600; defaults to 30.", "type": "integer", "minimum": 0, "maximum": 600},
		"run_timeout_s": map[string]any{"description": "Optional child lifetime in seconds for start. Omit to let it run until the session run ends.", "type": "integer", "minimum": 1, "maximum": 86400},
		"from_end":      map[string]any{"description": "Read the last 4096 captured bytes and return their absolute offsets.", "type": "boolean"},
		"purpose":       purposeSchema(),
		"intent":        commandIntentSchema(),
	}
	addDirectLaunchSchema(properties)
	return map[string]any{"type": "object", "properties": properties}
}
func (p *Process) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	d := p.CallDetailed(ctx, s, args)
	return d.Content, d.Err
}
func (p *Process) CallDetailed(ctx context.Context, s *session.Session, args map[string]any) CallDetail {
	return p.call(ctx, s, args, false)
}
func (p *Process) CallAsOperator(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	d := p.call(ctx, s, args, true)
	return d.Content, d.Err
}
func (p *Process) CallAsOperatorDetailed(ctx context.Context, s *session.Session, args map[string]any) CallDetail {
	return p.call(ctx, s, args, true)
}
func (p *Process) OperatorCommandWith(args map[string]any, additional []string) (OperatorCommand, bool) {
	if ProcessAction(args) != "start" {
		return OperatorCommand{}, false
	}
	return p.shell.OperatorCommandWith(args, additional)
}

func ProcessAction(args map[string]any) string {
	action, valid := args["action"].(string)
	if !valid && args["action"] != nil {
		return ""
	}
	command, _ := args["command"].(string)
	if action == "" && strings.TrimSpace(command) != "" {
		return "start"
	}
	return action
}

func (p *Process) call(ctx context.Context, s *session.Session, args map[string]any, operator bool) CallDetail {
	action := ProcessAction(args)
	if action == "" {
		return CallDetail{Err: failuref(FailureInvalidArgs, "pass an action or a command to start")}
	}
	switch action {
	case "start", "list", "read", "write", "wait", "kill":
	default:
		return CallDetail{Err: failuref(FailureInvalidArgs, "action must be start, list, read, write, wait, or kill")}
	}
	if action != "start" {
		for _, key := range []string{"executable", "arguments", "working_directory", "environment"} {
			if _, present := args[key]; present {
				return CallDetail{Err: failuref(FailureInvalidArgs, "%s requires action start; use id for an existing process", key)}
			}
		}
		return p.control(ctx, s, args, action)
	}
	launch, launchErr := parseDirectLaunch(args)
	if launchErr != nil {
		return CallDetail{Err: launchErr}
	}
	command, _ := args["command"].(string)
	if launch != nil {
		command = DirectCommandText(args)
	} else if strings.TrimSpace(command) == "" {
		return CallDetail{Err: errors.New("command is required")}
	}
	cfg := p.shell.config()
	workspace, _ := s.WorkspaceLocation()
	if launch != nil {
		var outside outsideDecision
		var err error
		operator, outside, err = launch.prepare(ctx, s, cfg, args, operator)
		if err != nil {
			return CallDetail{Err: err}
		}
		if outside.card != "" {
			return CallDetail{Content: "command was not started: " + outside.card, OperatorOverrideReason: outside.card, Metadata: outsideMetadata(outside.folders, true)}
		}
		if !operator && cfg.ServiceAccount.Enabled && !cfg.OperatorContext {
			if reason := p.shell.directOperatorReason(launch); reason != "" {
				return CallDetail{Content: reason, OperatorOverrideReason: reason}
			}
		}
		workspace = launch.directory
		if operator || cfg.OperatorContext || !cfg.ServiceAccount.Enabled {
			if err := confirmOperatorExecution(ctx, cfg, s, OperatorInvocation{
				Tool: "process", Workspace: workspace, Executable: launch.resolved, Arguments: launch.arguments, Args: args,
			}); err != nil {
				return CallDetail{Err: declareCause(err, FailureDenied)}
			}
		}
	} else {
		if denied := deniedCommand(command, cfg.Deny); denied != "" {
			return CallDetail{Err: fmt.Errorf("command blocked by deny list entry %q", denied)}
		}
		outside := outsideCommandDecision(command, s, cfg.TrustedFolders)
		if !operator && outside.trusted && outside.card == "" && outside.missing == "" && cfg.ServiceAccount.Enabled && !cfg.OperatorContext {
			operator = true
		}
		if !operator && !cfg.ServiceAccount.Enabled && !cfg.OperatorContext && outside.card != "" {
			return CallDetail{Content: "command was not started: " + outside.card, OperatorOverrideReason: outside.card, Metadata: outsideMetadata(outside.folders, true)}
		}
		if !operator && cfg.ServiceAccount.Enabled && !cfg.OperatorContext {
			if name := operatorOnlyInterpreter(command, exec.LookPath, operatorHome()); name != "" {
				reason := name + " runs only as you; needs Run as you"
				return CallDetail{Content: reason, OperatorOverrideReason: reason}
			}
		}
	}
	p.mu.Lock()
	runID := s.Snapshot().Run.RunID
	running := p.starting[s.ID]
	var ended []*managedProcess
	for _, item := range p.items {
		if item.sessionID == s.ID {
			select {
			case <-item.done:
				if item.treeActive() {
					running++
				} else if item.runID == runID {
					ended = append(ended, item)
				}
			default:
				running++
			}
		}
	}
	if running >= 4 {
		p.mu.Unlock()
		return CallDetail{Err: errors.New("at most 4 processes may run in one chat")}
	}
	if len(ended) >= retainedProcessesPerRun {
		sort.Slice(ended, func(i, j int) bool { return ended[i].started.Before(ended[j].started) })
		delete(p.items, ended[0].id)
	}
	p.starting[s.ID]++
	p.mu.Unlock()
	reserved := true
	defer func() {
		if reserved {
			p.mu.Lock()
			p.unreserve(s.ID)
			p.mu.Unlock()
		}
	}()
	var key [8]byte
	if _, err := rand.Read(key[:]); err != nil {
		return CallDetail{Err: err}
	}
	id := fmt.Sprintf("p%x", key)
	started := time.Now()
	initial := CommandOutcome{ID: id, Run: runID, State: "launched", Purpose: commandPurpose(args), Operation: CommandOperation(command)}
	output := newProcessWindow(processOutputLimit)
	var executable string
	var proc runningShellProcess
	var service bool
	var err error
	if launch == nil {
		host := shellHostFor(cfg)
		executable = host.Executable
		executed := shellCommandForHost(host, command)
		observed, steps := prepareCommandSteps(command, host.Version != "", observesPowerShellCommand(cfg.Command), false)
		output.steps = steps
		if observed != command {
			executed = powerShellUTF8Output + observed
		}
		argv := append(append([]string(nil), cfg.Command[1:]...), executed)
		proc, service, err = p.shell.startBackground(cfg, workspace, argv, output, operator)
	} else {
		executable = launch.resolved
		output.childEnv = launch.environment
		proc, service, err = p.shell.startBackgroundExecutable(cfg, executable, workspace, launch.arguments, output, operator)
	}
	scope := commandExecutionScope(workspace, executable, commandActor(cfg, operator, service))
	if launch == nil {
		initial.RetryKey, initial.RetryTarget = retryOperation(command, workspace, scope)
	} else {
		initial.RetryKey, initial.RetryTarget = launch.retryKey(scope), retryTargetName(launch.resolved)
	}
	initial.RetryScope = scope
	if err != nil {
		var required *operatorOverrideRequired
		if errors.As(err, &required) {
			return CallDetail{Content: "service-account process was not started: " + required.reason, OperatorOverrideReason: required.reason}
		}
		initial.State = "launch_failed"
		initial.Diagnostic = retryDiagnostic(err.Error())
		initial.ElapsedMS = time.Since(started).Milliseconds()
		return CallDetail{Err: err, Metadata: map[string]any{"command_outcome": initial}}
	}
	item := &managedProcess{id: id, sessionID: s.ID, runID: runID, command: command, purpose: initial.Purpose, operation: initial.Operation,
		retryKey: initial.RetryKey, target: initial.RetryTarget, scope: scope, workspace: workspace,
		state: "running", started: started, process: proc, output: output, done: make(chan struct{}),
		executionIdentity: launchedIdentity(cfg, service)}
	if launch != nil {
		item.directVerificationTarget = launch.verificationTarget()
	}
	p.mu.Lock()
	p.unreserve(s.ID)
	reserved = false
	p.items[id] = item
	p.mu.Unlock()
	var deadline *time.Timer
	if seconds := number(args["run_timeout_s"], 0); seconds > 0 {
		deadline = time.AfterFunc(time.Duration(min(seconds, 86400))*time.Second, func() { item.stop("timed_out") })
	}
	go func() {
		exit, err := proc.Wait()
		if deadline != nil {
			deadline.Stop()
		}
		skipped := false
		if err == nil && exit == 0 && item.purpose == "verification" && output.steps == nil {
			retained, _ := output.processBounds()
			if retained == 0 && goVerificationCommand(command, launch) {
				skipped = onlySkippedGoTests(output.String())
			}
		}
		item.mu.Lock()
		item.exit, item.err, item.ended = exit, err, time.Now()
		switch {
		case item.stopState != "":
			item.state = item.stopState
		case err != nil:
			item.state = "unknown"
		default:
			item.state = "exited"
			item.verificationSkipped = skipped
		}
		item.mu.Unlock()
		item.treeActive()
		close(item.done)
	}()
	detail := CallDetail{Content: "started " + id, OperatorContext: operator || cfg.OperatorContext, Metadata: map[string]any{"command_outcome": initial}}
	identifyExecution(&detail, item.executionIdentity)
	if launch != nil {
		detail.Content += "\nWorking directory: " + workspace
		detail.Metadata["working_directory"], detail.Metadata["resolved_executable"] = workspace, executable
	}
	return detail
}

func (p *Process) unreserve(sessionID string) {
	p.starting[sessionID]--
	if p.starting[sessionID] == 0 {
		delete(p.starting, sessionID)
	}
}

func (item *managedProcess) stop(state string) {
	item.mu.Lock()
	ended := !item.ended.IsZero()
	if !ended && item.stopState == "" {
		item.stopState = state
	}
	item.mu.Unlock()
	if ended && !item.treeActive() {
		return
	}
	item.process.KillTree()
}

func processDetail(content string, outcome CommandOutcome) CallDetail {
	if note := commandEvidenceNote(outcome); note != "" {
		content = strings.TrimSpace(content + "\n" + note)
	}
	detail := CallDetail{Content: content, Metadata: map[string]any{"command_outcome": outcome}}
	identifyExecution(&detail, outcome.ExecutionIdentity)
	return detail
}

func (p *Process) control(ctx context.Context, s *session.Session, args map[string]any, action string) CallDetail {
	runID := s.Snapshot().Run.RunID
	if action == "list" {
		p.mu.Lock()
		lines := []string{}
		var outcomes []CommandOutcome
		for _, v := range p.items {
			if v.sessionID == s.ID && v.runID == runID {
				outcome := v.outcome()
				state := outcome.State
				if outcome.Exit != nil {
					state = fmt.Sprintf("exit=%d", *outcome.Exit)
				}
				if note := commandEvidenceNote(outcome); note != "" {
					state += " " + note
				}
				lines = append(lines, v.id+" "+state+" "+v.command)
				outcomes = append(outcomes, outcome)
			}
		}
		p.mu.Unlock()
		sort.Strings(lines)
		if len(lines) == 0 {
			return CallDetail{Content: "no processes"}
		}
		return CallDetail{Content: strings.Join(lines, "\n"), Metadata: map[string]any{"command_outcomes": outcomes}}
	}
	id, _ := args["id"].(string)
	if id == "" {
		return CallDetail{Err: failuref(FailureInvalidArgs, "id is required for %s", action)}
	}
	p.mu.Lock()
	item := p.items[id]
	p.mu.Unlock()
	if item == nil || item.sessionID != s.ID || item.runID != runID {
		return CallDetail{Err: errors.New("process not found in this run")}
	}
	switch action {
	case "read":
		offset := int64(number(args["offset"], 0))
		tail, _ := args["from_end"].(bool)
		outcome := item.outcome()
		read := item.output.readProcess(offset, tail, !outcome.Terminal())
		outcome.Retained, outcome.Next = read.base, read.next
		outcome.OutputState = read.state
		return processDetail(read.limits()+"\n"+read.text, outcome)
	case "write":
		input, ok := args["input"].(string)
		if !ok {
			return CallDetail{Err: failuref(FailureInvalidArgs, "input is required for write")}
		}
		interactive, ok := item.process.(interactiveShellProcess)
		if !ok {
			return CallDetail{Err: errors.New("process input is closed")}
		}
		if err := interactive.WriteInput([]byte(input)); err != nil {
			return CallDetail{Err: err}
		}
		return processDetail("input written", item.outcome())
	case "kill":
		if outcome := item.outcome(); outcome.Terminal() && !item.treeActive() {
			return processDetail("already finished "+id, outcome)
		}
		item.stop("cancelled")
		select {
		case <-item.done:
			return processDetail("killed "+id, item.outcome())
		case <-ctx.Done():
			return CallDetail{Err: ctx.Err()}
		case <-time.After(5 * time.Second):
			return CallDetail{Err: errors.New("process tree did not stop within 5 seconds")}
		}
	case "wait":
		timeout := time.Duration(min(number(args["timeout_s"], 30), 600)) * time.Second
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-item.done:
			return item.waitResult()
		case <-ctx.Done():
			return CallDetail{Err: ctx.Err(), Metadata: map[string]any{"command_outcome": item.outcome()}}
		case <-timer.C:
			select {
			case <-item.done:
				return item.waitResult()
			default:
				outcome := item.outcome()
				outcome.WaitTimedOut = !outcome.Terminal()
				if !outcome.WaitTimedOut {
					return item.waitResult()
				}
				return processDetail("still running (wait timed out; child continues)", outcome)
			}
		}
	default:
		return CallDetail{Err: errors.New("action must be start, list, read, write, wait, or kill")}
	}
}

func (item *managedProcess) waitResult() CallDetail {
	outcome := item.outcome()
	if outcome.Passed() && outcome.Purpose == "verification" {
		if item.directVerificationTarget != "" {
			outcome.Verification = verifiedProjectTarget(item.directVerificationTarget, item.workspace, item.scope, item.operation)
		} else {
			outcome.Verification = verifiedProjectCommand(item.command, item.workspace, item.scope)
		}
	}
	if item.err != nil {
		return CallDetail{Err: item.err, Metadata: map[string]any{"command_outcome": outcome}}
	}
	status := fmt.Sprintf("exit=%d", item.exit)
	if item.output.inheritedOutput {
		status += "\n" + inheritedOutputNotice
	}
	if outcome.Failed() {
		tail := item.output.readProcess(0, true, false)
		status += fmt.Sprintf("\nchild=%s · %d ms\n%s\nInspect the output using process read with from_end=true.", outcome.State, outcome.ElapsedMS, tail.limits())
		if tail.text != "" {
			status += "\n" + tail.text
		}
	}
	return processDetail(status, outcome)
}

func (p *Process) KillRun(sessionID, runID string) {
	p.FinishRun(sessionID, runID, "interrupted")
}

func (p *Process) FinishRun(sessionID, runID, state string) []CommandOutcome {
	p.mu.Lock()
	list := []*managedProcess{}
	for _, v := range p.items {
		if v.sessionID == sessionID && v.runID == runID {
			list = append(list, v)
			delete(p.items, v.id)
		}
	}
	p.mu.Unlock()
	for _, v := range list {
		select {
		case <-v.done:
			if v.treeActive() {
				v.process.KillTree()
			}
		default:
			v.stop(state)
		}
	}
	deadline := time.After(5 * time.Second)
	sort.Slice(list, func(i, j int) bool { return list[i].started.Before(list[j].started) })
	var outcomes []CommandOutcome
	waiting := true
	for _, v := range list {
		if waiting {
			select {
			case <-v.done:
			case <-deadline:
				waiting = false
			}
		}
		out := v.outcome()
		if !out.Terminal() {
			out.State = "unknown"
		}
		outcomes = append(outcomes, out)
	}
	return outcomes
}
func (p *Process) KillAll() {
	p.mu.Lock()
	list := []*managedProcess{}
	for _, v := range p.items {
		list = append(list, v)
	}
	p.items = map[string]*managedProcess{}
	p.mu.Unlock()
	for _, v := range list {
		v.stop("interrupted")
	}
	deadline := time.After(5 * time.Second)
	for _, v := range list {
		select {
		case <-v.done:
		case <-deadline:
			return
		}
	}
}
