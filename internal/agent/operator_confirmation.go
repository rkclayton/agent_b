package agent

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"unicode"

	"harness/internal/config"
	"harness/internal/session"
	"harness/internal/tools"
)

const commandDeniedByPerson = "The person said no to this command. Do not ask for it again; go on without it or say what you could not do."

type commandDecisionKey struct{}
type commandDecision struct {
	name   string
	args   map[string]any
	denied bool
}

type operatorReviewOwnerKey struct{}

type operatorReviewOwner struct {
	chat  *session.Session
	runID string
}

// operatorReviewTarget is the chat whose person answers this confirmation: a
// helper's card goes to the chat that started the helper.
func operatorReviewTarget(ctx context.Context, chat *session.Session, runID, callID string) (*session.Session, string, string) {
	owner, _ := ctx.Value(operatorReviewOwnerKey{}).(operatorReviewOwner)
	if owner.chat != nil && chat.ParentSessionID == owner.chat.ID {
		return owner.chat, owner.runID, chat.ID + ":" + callID
	}
	return chat, runID, callID
}

// untrustedConfirmOff reports whether the person chose "Don't ask again in
// this chat" for this chat or for the chat that started this helper.
func untrustedConfirmOff(ctx context.Context, chat *session.Session) bool {
	target, _, _ := operatorReviewTarget(ctx, chat, "", "")
	return chat.UntrustedConfirmOff() || target.UntrustedConfirmOff()
}

func (r *Runner) waitOperatorReview(ctx context.Context, chat *session.Session, runID, callID, name string, args map[string]any) (string, error) {
	target, targetRun, targetCall := operatorReviewTarget(ctx, chat, runID, callID)
	source := chat.OutsideSource()
	if source == "" {
		source = target.OutsideSource()
	}
	if source != "" {
		args["outside_source"] = source
	}
	args["outside_kind"] = outsideKind(source)
	// item 35a: a helper's card, shown in the chat that started it, says a helper asks
	if target != chat {
		args["from_helper"] = true
	}
	decision, err := r.gate.WaitBoundaryDecision(ctx, target, targetRun, targetCall, name, args)
	// "Don't ask again in this chat" ends this confirmation for the chat and
	// its helpers, and runs this one command exactly as "Run once" does. It
	// grants nothing else: no identity, shell or file grant follows from it.
	if err == nil && decision == "session" {
		target.SetUntrustedConfirmOff()
		decision = "once"
	}
	return decision, err
}

// MaxCommandPurpose is the longest purpose sentence the confirmation shows.
const MaxCommandPurpose = 160

// commandPurpose is the model's optional one sentence about why it needs the
// command, made inert: control, format and direction-changing characters
// go, line breaks and runs of space become one space, markup brackets are
// dropped, and the result is cut at MaxCommandPurpose characters.
func commandPurpose(args map[string]any) string {
	raw, _ := args["purpose"].(string)
	var out strings.Builder
	space := false
	for _, char := range raw {
		switch {
		case char == '<' || char == '>':
			continue
		case unicode.IsSpace(char):
			space = out.Len() > 0
			continue
		case unicode.IsControl(char) || unicode.Is(unicode.Cf, char) || unicode.In(char, unicode.Bidi_Control):
			continue
		}
		if space {
			out.WriteByte(' ')
			space = false
		}
		out.WriteRune(char)
	}
	text := []rune(out.String())
	if len(text) > MaxCommandPurpose {
		return strings.TrimSpace(string(text[:MaxCommandPurpose-1])) + "…"
	}
	return string(text)
}

func operatorReviewArgs(name, workspace string, args map[string]any) map[string]any {
	arguments := map[string]any{}
	for key, value := range sanitizedToolArguments(name, args) {
		if key != "purpose" {
			arguments[key] = value
		}
	}
	review := map[string]any{
		"untrusted_operator_confirmation": true,
		"working_folder":                  workspace,
		"arguments":                       arguments,
	}
	if purpose := commandPurpose(args); purpose != "" {
		review["purpose"] = purpose
	}
	return review
}

func (r *Runner) reviewOperatorInvocation(ctx context.Context, chat *session.Session, runID, callID string) context.Context {
	return tools.WithOperatorConfirmation(ctx, func(wait context.Context, invocation tools.OperatorInvocation) error {
		if untrustedConfirmOff(wait, chat) {
			return nil
		}
		args := operatorReviewArgs(invocation.Tool, invocation.Workspace, invocation.Args)
		// item 34g: with the experimental check on (and someone there to ask),
		// a clean "matches" runs the command without the card
		if r.cfg().Shell.QuickCheckUntrusted && !chat.Unattended {
			target, targetRun, _ := operatorReviewTarget(wait, chat, runID, callID)
			command := commandText(invocation.Args)
			if tools.DirectCommandText(invocation.Args) != "" {
				command = tools.DirectCommandText(map[string]any{"executable": invocation.Executable, "arguments": invocation.Arguments})
			}
			verdict := r.quickCheckCommand(wait, target, invocation.Tool, command, invocation.Workspace)
			r.recordCommandCheck(target, targetRun, invocation.Tool, verdict)
			if verdict.Verdict == "matches" && verdict.Failure == "" {
				return nil
			}
			args["quick_check"], args["quick_check_reason"] = "unmatched", quickCheckUnmatched
		}
		args["executable"] = invocation.Executable
		args["launch_arguments"] = invocation.Arguments
		decision, err := r.waitOperatorReview(wait, chat, runID, callID+":untrusted-operator", invocation.Tool+".operator_override", args)
		if err != nil {
			return err
		}
		if decision == "deny" && !chat.Unattended {
			return errors.New(commandDeniedByPerson)
		}
		if !approvalGranted(decision) {
			return errors.New("your confirmation is required to run this after reading untrusted content")
		}
		return nil
	})
}

// outsideSource names, in the harness's own words, the outside content a tool
// result brought into the chat. It uses only what the harness recorded about
// the call — a host, a file name, a service name — never the content itself.
// ownService says the call names a service saved in his settings by name; a bare address is not
// one, even when it reaches the same host.
func ownService(cfg config.Config, args map[string]any) bool {
	name, _ := args["service"].(string)
	name = strings.TrimSpace(name)
	if name == "" || strings.Contains(name, "://") {
		return false
	}
	_, saved := cfg.Services[name]
	return saved
}

func outsideSource(name string, args map[string]any) string {
	text := func(key string) string { value, _ := args[key].(string); return strings.TrimSpace(value) }
	switch name {
	case "fetch_url":
		if parsed, err := url.Parse(text("url")); err == nil && parsed.Hostname() != "" {
			return "a web page from " + parsed.Hostname()
		}
		return "a web page"
	case "web_search":
		return "web search results"
	case "read_file":
		if base := filepath.Base(filepath.FromSlash(text("path"))); base != "" && base != "." {
			return "the file " + base
		}
		return "a file"
	case "call_service":
		if service := text("service"); service != "" {
			return "a reply from " + service
		}
		return "a service reply"
	case "delegate":
		return "a helper's report"
	case "screen_picture":
		return "a picture of this machine's screen"
	}
	return "a " + name + " result"
}

// outsideKind is the fixed word for an outsideSource sentence, for telemetry's
// approval.wait (docs/telemetry-trace.md, item 34z): never the sentence itself.
func outsideKind(source string) string {
	switch {
	case strings.HasPrefix(source, "a web page"):
		return "web_page"
	case source == "web search results":
		return "search"
	case strings.HasPrefix(source, "the attached file") || source == "an attached file":
		return "attachment"
	case strings.HasPrefix(source, "a reply from ") || source == "a service reply":
		return "service"
	case source == "a saved tool result":
		return "saved_result"
	case source == "a helper's report":
		return "helper"
	}
	return "other"
}

// commandText is the command or script a launch would run, for the check.
func commandText(args map[string]any) string {
	for _, key := range []string{"command", "script", "source", "code"} {
		if value, ok := args[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return tools.DirectCommandText(args)
}
