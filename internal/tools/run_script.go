package tools

import (
	"context"
	"errors"
	"strings"

	"harness/internal/hostplatform"
	"harness/internal/session"
)

type RunScript struct{ shell *Shell }

func NewRunScript(shell *Shell) *RunScript { return &RunScript{shell: shell} }
func (*RunScript) Name() string            { return "run_script" }
func (t *RunScript) Description() string {
	dialect, guidance := hostScriptDescription(t.shell)
	return "Run multi-line " + dialect + ", Python or Node source from standard input without creating a script file. " + commandFolderDescription + guidance
}

func (t *RunScript) Schema() map[string]any {
	languages := []string{hostplatform.ScriptLanguage, "python", "node"}
	language, _ := hostScriptDescription(nil)
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"language":     map[string]any{"description": "Interpreter for the source: " + language + ", Python, or Node.js.", "type": "string", "enum": languages},
			"source":       map[string]any{"description": "Script text passed to the selected interpreter.", "type": "string"},
			"timeout_s":    map[string]any{"description": "Execution time limit in seconds; omit for the configured command timeout.", "type": "integer"},
			"deliverables": deliverablesSchema(),
			"purpose":      purposeSchema(),
			"intent":       commandIntentSchema(),
		},
		"required": []string{"language", "source"},
	}
}
func (t *RunScript) Call(ctx context.Context, item *session.Session, args map[string]any) (string, error) {
	detail := t.CallDetailed(ctx, item, args)
	return detail.Content, detail.Err
}
func (t *RunScript) CallDetailed(ctx context.Context, item *session.Session, args map[string]any) CallDetail {
	return t.call(ctx, item, args, false)
}
func (t *RunScript) CallAsOperator(ctx context.Context, item *session.Session, args map[string]any) (string, error) {
	detail := t.call(ctx, item, args, true)
	return detail.Content, detail.Err
}
func (t *RunScript) CallAsOperatorDetailed(ctx context.Context, item *session.Session, args map[string]any) CallDetail {
	return t.call(ctx, item, args, true)
}
func (t *RunScript) call(ctx context.Context, item *session.Session, args map[string]any, forceOperator bool) (detail CallDetail) {
	if t == nil || t.shell == nil {
		return CallDetail{Err: failuref(FailureInternal, "run_script runtime is unavailable")}
	}
	cfg := t.shell.config()
	defer func() { detail.OperatorContext = cfg.OperatorContext && !forceOperator }()
	language, _ := args["language"].(string)
	source, sourceOK := args["source"].(string)
	if !sourceOK || strings.TrimSpace(source) == "" {
		return CallDetail{Err: failuref(FailureInvalidArgs, "source is required; pass the script text in source")}
	}
	if denied := deniedCommand(source, cfg.Deny); denied != "" {
		return CallDetail{Err: failuref(FailureDenied, "source blocked by deny list entry %q", denied)}
	}
	var executable string
	var argv []string
	var powerShell powerShellHost
	switch strings.ToLower(strings.TrimSpace(language)) {
	case hostplatform.ScriptLanguage:
		powerShell, argv = hostScriptInterpreter(cfg)
		executable = powerShell.Executable
	case "python":
		resolved, reason := usableInterpreter("python")
		if reason != "" {
			return CallDetail{Err: failuref(FailureNotFound, "%s", reason)}
		}
		executable, argv = resolved, []string{"-"}
	case "node":
		resolved, reason := usableInterpreter("node")
		if reason != "" {
			return CallDetail{Err: failuref(FailureNotFound, "%s", reason)}
		}
		executable, argv = resolved, []string{"-"}
	default:
		return CallDetail{Err: failuref(FailureInvalidArgs, "language must be %s, python, or node", hostplatform.ScriptLanguage)}
	}
	timeout := commandTimeout(args["timeout_s"], cfg)
	output := newLockedBuffer(ctx)
	outside := outsideCommandDecision(source, item, cfg.TrustedFolders)
	if !forceOperator && outside.trusted && outside.card == "" && outside.missing == "" && cfg.ServiceAccount.Enabled && !cfg.OperatorContext {
		forceOperator = true
	}
	if !forceOperator && !cfg.ServiceAccount.Enabled && !cfg.OperatorContext {
		if outside.card != "" {
			return CallDetail{Content: "script was not started: " + outside.card, OperatorOverrideReason: outside.card, Metadata: outsideMetadata(outside.folders, true)}
		}
	}
	workspace, _ := item.WorkspaceLocation()
	if forceOperator || cfg.OperatorContext || !cfg.ServiceAccount.Enabled {
		if err := confirmOperatorExecution(ctx, cfg, item, OperatorInvocation{
			Tool: "run_script", Workspace: workspace, Executable: executable, Arguments: argv, Args: args,
		}); err != nil {
			return CallDetail{Err: declareCause(err, FailureDenied)}
		}
	}
	changes := beginCommandChanges(ctx, workspace, source, args)
	executed, steps := prepareCommandSteps(source, powerShell.Version != "", true, true)
	output.steps = steps
	process, usedService, err := t.shell.startInput(cfg, executable, argv, []byte(executed), workspace, output, forceOperator)
	if err != nil {
		var required *operatorOverrideRequired
		if errors.As(err, &required) {
			return CallDetail{Content: "service-account script was not started: " + required.reason, OperatorOverrideReason: required.reason, Metadata: outsideMetadata(outside.folders, false)}
		}
		return CallDetail{Err: declareCause(err, FailureInternal)}
	}
	detail = waitShellProcess(ctx, process, usedService, timeout, cfg, output)
	annotateCommandOutcome(&detail, item, args, language+"\x00"+source, workspace, commandExecutionScope(workspace, executable, commandActor(cfg, forceOperator, usedService)), nil)
	changes.finish(ctx, detail)
	return powerShellTextWriteNotice(powerShell, source, detail)
}
