package agent

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

const (
	shellGrantPolicy                = "shell_policy"
	shellGrantBoundary              = "shell_boundary"
	shellGrantOperatorCommand       = "operator_command"
	shellGrantUntrustedConfirmation = "untrusted_confirmation"
)

type shellRunGrant struct {
	Rule       string `json:"rule"`
	Identity   string `json:"identity"`
	Executable string `json:"executable,omitempty"`
}
type shellSessionGrant struct {
	shellRunGrant
	RunID string
}

func shellGrantKey(sessionID, runID string) string { return sessionID + "\x00" + runID }

func (r *Runner) hasShellGrant(sessionID, runID, rule, executable string) bool {
	r.shellGrantMu.Lock()
	defer r.shellGrantMu.Unlock()
	for _, grant := range r.shellGrants[shellGrantKey(sessionID, runID)] {
		if grant.Rule == rule && strings.EqualFold(grant.Executable, executable) {
			return true
		}
	}
	for _, stored := range r.shellSessionGrants[sessionID] {
		grant := stored.shellRunGrant
		if grant.Rule == rule && strings.EqualFold(grant.Executable, executable) {
			return true
		}
	}
	return false
}

func (r *Runner) grantShellSession(s *session.Session, runID string, grant shellRunGrant) {
	r.shellGrantMu.Lock()
	if r.shellSessionGrants == nil {
		r.shellSessionGrants = map[string][]shellSessionGrant{}
	}
	for _, existing := range r.shellSessionGrants[s.ID] {
		if existing.Rule == grant.Rule && strings.EqualFold(existing.Executable, grant.Executable) {
			r.shellGrantMu.Unlock()
			return
		}
	}
	r.shellSessionGrants[s.ID] = append(r.shellSessionGrants[s.ID], shellSessionGrant{shellRunGrant: grant, RunID: runID})
	r.shellGrantMu.Unlock()
	if r.bus != nil {
		r.bus.Publish(events.New(events.ShellGrant, s.ID, runID, shellGrantData(runID, "session", grant, "")))
	}
}

func (r *Runner) grantShellRun(s *session.Session, runID string, grant shellRunGrant) {
	key := shellGrantKey(s.ID, runID)
	r.shellGrantMu.Lock()
	if r.shellGrants == nil {
		r.shellGrants = map[string][]shellRunGrant{}
	}
	for _, existing := range r.shellGrants[key] {
		if existing.Rule == grant.Rule && strings.EqualFold(existing.Executable, grant.Executable) {
			r.shellGrantMu.Unlock()
			return
		}
	}
	r.shellGrants[key] = append(r.shellGrants[key], grant)
	r.shellGrantMu.Unlock()
	if r.bus != nil {
		r.bus.Publish(events.New(events.ShellGrant, s.ID, runID, shellGrantData(runID, "run", grant, "")))
	}
}

func (r *Runner) lapseShellGrants(s *session.Session, runID string) {
	key := shellGrantKey(s.ID, runID)
	r.shellGrantMu.Lock()
	grants := append([]shellRunGrant(nil), r.shellGrants[key]...)
	delete(r.shellGrants, key)
	r.shellGrantMu.Unlock()
	sort.Slice(grants, func(i, j int) bool {
		if grants[i].Rule == grants[j].Rule {
			return grants[i].Executable < grants[j].Executable
		}
		return grants[i].Rule < grants[j].Rule
	})
	for _, grant := range grants {
		if r.bus != nil {
			r.bus.Publish(events.New(events.ShellGrantLapsed, s.ID, runID, shellGrantData(runID, "run", grant, "run ended")))
		}
	}
}

// LapseSessionGrants closes only grants scoped to the durable chat. Run grants
// retain their existing run-end lifecycle.
func (r *Runner) LapseSessionGrants(sessionID string) {
	r.lapseSessionGrants(sessionID, "session closed")
	r.ForgetHelpers(sessionID) // 2rt check 13: a closed chat's helper results go with it
}

func (r *Runner) RevokeSessionGrants(sessionID string) {
	r.lapseSessionGrants(sessionID, "revoked by the user")
}

// RevokeChatGrants is the chat's Revoke (item 34w, audit row 7): it lapses the
// chat's grants and turns the command confirmation's "Don't ask again in this
// chat" back on, recording that with the same lapse event the grants use.
func (r *Runner) RevokeChatGrants(s *session.Session) {
	r.RevokeSessionGrants(s.ID)
	if s.ClearUntrustedConfirmOff() && r.bus != nil {
		r.bus.Publish(events.New(events.ShellGrantLapsed, s.ID, "", map[string]any{"scope": "session", "rule": shellGrantUntrustedConfirmation, "identity": "operator", "reason": "revoked by the user"}))
	}
}

func (r *Runner) lapseSessionGrants(sessionID, reason string) {
	r.identityGrantMu.Lock()
	delete(r.identityChatGrants, sessionID)
	r.identityGrantMu.Unlock()
	r.policyGrantMu.Lock()
	delete(r.policyChatGrants, sessionID)
	r.policyGrantMu.Unlock()
	r.delegateMu.Lock()
	for key := range r.delegateApproved {
		if strings.HasPrefix(key, sessionID+"\x00") {
			delete(r.delegateApproved, key)
		}
	}
	r.delegateMu.Unlock()

	r.shellGrantMu.Lock()
	shellGrants := append([]shellSessionGrant(nil), r.shellSessionGrants[sessionID]...)
	delete(r.shellSessionGrants, sessionID)
	r.shellGrantMu.Unlock()
	sort.Slice(shellGrants, func(i, j int) bool {
		if shellGrants[i].Rule == shellGrants[j].Rule {
			return shellGrants[i].Executable < shellGrants[j].Executable
		}
		return shellGrants[i].Rule < shellGrants[j].Rule
	})
	for _, stored := range shellGrants {
		if r.bus != nil {
			r.bus.Publish(events.New(events.ShellGrantLapsed, sessionID, stored.RunID, shellGrantData(stored.RunID, "session", stored.shellRunGrant, reason)))
		}
	}

	r.fileGrantMu.Lock()
	fileRunID := r.fileSessionGrants[sessionID]
	delete(r.fileSessionGrants, sessionID)
	r.fileGrantMu.Unlock()
	if fileRunID != "" {
		r.publishFileGrant(events.FileGrantLapsed, sessionID, fileRunID, "session", reason)
	}
}

func shellGrantData(runID, scope string, grant shellRunGrant, reason string) map[string]any {
	data := map[string]any{"run_id": runID, "scope": scope, "rule": grant.Rule, "identity": grant.Identity}
	if grant.Executable != "" {
		data["executable"] = grant.Executable
	}
	if reason != "" {
		data["reason"] = reason
	}
	return data
}

func (r *Runner) executeOperatorCommand(ctx context.Context, s *session.Session, runID, callID, name string, args map[string]any, command tools.OperatorCommand) tools.CallOutcome {
	if r.hasIdentityChatGrant(s.ID, identityKind(name)) {
		return r.callConfiguredCommandAsOperator(ctx, s, name, args)
	}
	if !r.hasShellGrant(s.ID, runID, shellGrantOperatorCommand, command.Executable) {
		approvalArgs := map[string]any{
			"command": args["command"], "identity": "Agent_b user (not Administrator)",
			"reason": fmt.Sprintf("Run as you command rule: %s runs as you for this run", command.Name),
			"rule":   shellGrantOperatorCommand, "executable": command.Executable,
			"scope": "run this configured Run as you command",
		}
		decision, err := r.gate.WaitBoundaryDecision(ctx, s, runID, callID, name+".operator_command", approvalArgs)
		if err != nil {
			return tools.CallOutcome{FailureClass: ClassDenied, Content: "error: Run as you command canceled"}
		}
		if !approvalGranted(decision) {
			return tools.CallOutcome{FailureClass: ClassDenied, Content: fmt.Sprintf("error: Run as you command rule: %s must run as the user; denied by user and not run as the service account", command.Name)}
		}
		if decision == "run" {
			r.grantShellRun(s, runID, shellRunGrant{Rule: shellGrantOperatorCommand, Identity: "operator", Executable: command.Executable})
		}
		// item 34w: "for this chat" on a configured command covers that command,
		// through its own grant; it grants no identity to anything else.
		if decision == "session" {
			r.grantShellSession(s, runID, shellRunGrant{Rule: shellGrantOperatorCommand, Identity: "operator", Executable: command.Executable})
		}
	}
	return r.callConfiguredCommandAsOperator(ctx, s, name, args)
}

// policyChatKey is what a policy card's "Yes, for this chat" covers (item 34w,
// audit row 5): a service call covers the service and method its card showed;
// any other tool keeps its name.
func policyChatKey(name string, args map[string]any) string {
	if name != "call_service" {
		return name
	}
	service, _ := args["service"].(string)
	method, _ := args["method"].(string)
	what := strings.ToUpper(strings.TrimSpace(method))
	if operation, _ := args["operation"].(string); what == "" && strings.TrimSpace(operation) != "" {
		what = "operation " + strings.TrimSpace(operation)
	}
	if tool, _ := args["tool"].(string); what == "" && strings.TrimSpace(tool) != "" {
		what = "tool " + strings.TrimSpace(tool)
	}
	if list, _ := args["list"].(bool); what == "" && list {
		what = "list"
	}
	return name + "\x00" + strings.TrimSpace(service) + "\x00" + what
}

// identityKind groups tools for a Run-as-you chat grant (item 34w): the file
// tools are one kind, the command tools another, and any other tool is its own.
func identityKind(name string) string {
	switch {
	case fileGrantTool(name):
		return "files"
	case name == "shell" || name == "run_script" || name == "process":
		return "commands"
	default:
		return name
	}
}

func (r *Runner) hasIdentityChatGrant(sessionID, kind string) bool {
	r.identityGrantMu.Lock()
	defer r.identityGrantMu.Unlock()
	return r.identityChatGrants[sessionID][kind] != ""
}

func (r *Runner) grantIdentityChat(sessionID, runID, kind string) {
	r.identityGrantMu.Lock()
	defer r.identityGrantMu.Unlock()
	if r.identityChatGrants == nil {
		r.identityChatGrants = map[string]map[string]string{}
	}
	if r.identityChatGrants[sessionID] == nil {
		r.identityChatGrants[sessionID] = map[string]string{}
	}
	r.identityChatGrants[sessionID][kind] = runID
}

// outsideFolderChatGrant is "Yes, for this chat" on the outside-folder card
// with no service identity: later outside-folder calls in the chat run without
// asking. It lapses with the chat's other grants.
const outsideFolderChatGrant = "outside_folder"

func (r *Runner) hasPolicyChatGrant(sessionID, name string) bool {
	r.policyGrantMu.Lock()
	defer r.policyGrantMu.Unlock()
	return r.policyChatGrants[sessionID][name]
}

func (r *Runner) grantPolicyChat(sessionID, name string) {
	r.policyGrantMu.Lock()
	defer r.policyGrantMu.Unlock()
	if r.policyChatGrants == nil {
		r.policyChatGrants = map[string]map[string]bool{}
	}
	if r.policyChatGrants[sessionID] == nil {
		r.policyChatGrants[sessionID] = map[string]bool{}
	}
	r.policyChatGrants[sessionID][name] = true
}

func (r *Runner) callConfiguredCommandAsOperator(ctx context.Context, s *session.Session, name string, args map[string]any) tools.CallOutcome {
	executionArgs := args
	cfg := r.cfg()
	if command, ok := args["command"].(string); ok && isPowerShellCommand(cfg.Shell.Command) {
		executionArgs = make(map[string]any, len(args))
		for key, value := range args {
			executionArgs[key] = value
		}
		executionArgs["command"] = command + `; if ($null -ne $LASTEXITCODE) { exit $LASTEXITCODE }`
	}
	return r.callShellAsOperator(ctx, s, name, executionArgs)
}

func isPowerShellCommand(command []string) bool {
	if len(command) == 0 {
		return false
	}
	name := strings.ToLower(strings.ReplaceAll(command[0], `\`, "/"))
	if slash := strings.LastIndex(name, "/"); slash >= 0 {
		name = name[slash+1:]
	}
	return name == "powershell" || name == "powershell.exe" || name == "pwsh" || name == "pwsh.exe"
}

func (r *Runner) callShellAsOperator(ctx context.Context, s *session.Session, name string, args map[string]any) tools.CallOutcome {
	if r.toolActivity != nil {
		r.toolActivity("started")
		defer r.toolActivity("completed")
	}
	outcome := r.tools.CallAsOperatorOutcome(ctx, s, name, args)
	if outcome.OK && strings.TrimSpace(outcome.Content) == "" {
		outcome.Content = "the tool completed with no output"
	}
	outcome.OperatorContext = true
	return outcome
}
