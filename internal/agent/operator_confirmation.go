package agent

import (
	"context"
	"errors"

	"harness/internal/session"
	"harness/internal/tools"
)

type operatorReviewOwnerKey struct{}

type operatorReviewOwner struct {
	chat  *session.Session
	runID string
}

func (r *Runner) waitOperatorReview(ctx context.Context, chat *session.Session, runID, callID, name string, args map[string]any) (string, error) {
	owner, _ := ctx.Value(operatorReviewOwnerKey{}).(operatorReviewOwner)
	if owner.chat != nil && chat.ParentSessionID == owner.chat.ID {
		return r.gate.WaitBoundaryDecision(ctx, owner.chat, owner.runID, chat.ID+":"+callID, name, args)
	}
	return r.gate.WaitBoundaryDecision(ctx, chat, runID, callID, name, args)
}

func operatorReviewArgs(name, workspace string, args map[string]any) map[string]any {
	return map[string]any{
		"untrusted_operator_confirmation": true,
		"working_folder":                  workspace,
		"arguments":                       sanitizedToolArguments(name, args),
		"reason":                          "This chat used untrusted content.",
	}
}

func (r *Runner) reviewOperatorInvocation(ctx context.Context, chat *session.Session, runID, callID string) context.Context {
	return tools.WithOperatorConfirmation(ctx, func(wait context.Context, invocation tools.OperatorInvocation) error {
		args := operatorReviewArgs(invocation.Tool, invocation.Workspace, invocation.Args)
		args["executable"] = invocation.Executable
		args["launch_arguments"] = invocation.Arguments
		decision, err := r.waitOperatorReview(wait, chat, runID, callID+":untrusted-operator", invocation.Tool+".operator_override", args)
		if err != nil {
			return err
		}
		if !approvalGranted(decision) {
			return errors.New("your confirmation is required to run this after reading untrusted content")
		}
		return nil
	})
}
