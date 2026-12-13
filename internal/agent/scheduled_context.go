package agent

import (
	"context"
	"strings"

	"harness/internal/config"
	"harness/internal/session"
)

func (r *Runner) scheduledGuidance(ctx context.Context, chat *session.Session, names []string, identityUnavailable bool) string {
	return r.scheduledGuidanceFor(ctx, chat, names, identityUnavailable, r.cfg())
}

func (r *Runner) scheduledGuidanceFor(ctx context.Context, chat *session.Session, names []string, identityUnavailable bool, cfg config.Config) string {
	var policy, notes []string
	offered := make(map[string]bool, len(names))
	for _, name := range names {
		offered[name] = true
		if name == "ask" {
			continue
		}
		if r.hasPolicyChatGrant(chat.ID, policyChatKey(name, nil)) {
			continue
		}
		if approvalRequired(cfg.Approval.Mode, name) || name == "run_script" && cfg.Shell.ServiceAccount.Enabled && !cfg.Shell.OperatorContext {
			policy = append(policy, name)
		}
	}
	if r.gate.unattended(chat) {
		notes = append(notes, "Approvals are unavailable in unattended runs.")
	} else {
		notes = append(notes, "This scheduled run can wait for approval in its chat.")
	}
	switch {
	case len(policy) != 0:
		notes = append(notes, "The current policy normally asks before: "+strings.Join(policy, ", ")+".")
		if offered["process"] && cfg.Approval.Mode != config.ApprovalModeAll {
			notes = append(notes, "Process status and control of an existing job do not start a new command.")
		}
	case cfg.Approval.Mode == config.ApprovalModeOff:
		notes = append(notes, "Routine policy approvals are off.")
	}
	notes = append(notes, "Outside-folder access and changes to skill definitions can require approval independently of the routine policy.")
	if identityUnavailable && cfg.Shell.ServiceAccount.Enabled && !cfg.Shell.OperatorContext {
		notes = append(notes, "The service identity is unavailable. Operations that require it cannot run until that setup is repaired.")
	}
	if offered["call_service"] {
		notes = append(notes, "Connector changes and services marked Require confirmation need approval. Credential setup needs a response in Settings.")
		if cfg.Approval.Mode == config.ApprovalModeMutating {
			notes = append(notes, "Non-read service requests can also need approval.")
		}
	}
	if cfg.Credentials.AskBeforeUse && (offered["call_service"] || offered["shell"]) {
		notes = append(notes, "Stored credentials may also require approval under their current grants.")
	}
	if (offered["shell"] || offered["run_script"] || offered["process"]) && cfg.Shell.ConfirmUntrustedOperator() && !untrustedConfirmOff(ctx, chat) {
		if chat.ExternalContentSeen() {
			notes = append(notes, "This chat has received outside content. Commands running as the user require confirmation after outside content.")
		} else {
			notes = append(notes, "Commands running as the user will require confirmation if this chat reads outside content.")
		}
		if cfg.Shell.QuickCheckUntrusted && !r.gate.unattended(chat) {
			notes = append(notes, "The configured quick check can confirm a matching command before an approval card.")
		}
	}
	if len(names) > 0 {
		notes = append(notes, "Calling an offered tool with only {\"reference_only\":true} returns its argument reference without running it.")
	}
	if offered["call_service"] && !(identityUnavailable && cfg.Shell.ServiceAccount.Enabled && !cfg.Shell.OperatorContext) && !approvalRequired(cfg.Approval.Mode, "call_service") {
		notes = append(notes, "Saved JSON arithmetic uses call_service aggregate with mode inspect or compute. The structured_only option on JSON reads returns references and coverage without repeating the data.")
	}
	if offered["schedule_state"] {
		notes = append(notes, "Prose alongside a tool call stays with that work. The completed reply is the report. Ordinary state changes commit with it; silent checkpoints use checkpoint:true.")
	}
	notes = append(notes, "If authority remains necessary to finish, report the unfinished step and the approval or access it needs.")
	return strings.Join(notes, "\n")
}

func scheduledPolicyDenial(ctx context.Context, chat *session.Session) string {
	if session.IsScheduledRun(ctx) && chat.Unattended {
		return "error: approval is unavailable for this step in an unattended run; run the step attended to request it"
	}
	return "error: call denied by user"
}
