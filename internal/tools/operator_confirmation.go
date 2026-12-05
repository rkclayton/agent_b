package tools

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"

	"harness/internal/config"
	"harness/internal/session"
)

type OperatorInvocation struct {
	Tool, Workspace, Executable string
	Arguments                   []string
	Args                        map[string]any
}

type OperatorConfirmation func(context.Context, OperatorInvocation) error

type operatorConfirmationKey struct{}
type reviewedOperatorCallKey struct{}

type reviewedOperatorCall struct {
	tool, workspace, args string
	used                  atomic.Bool
}

func WithOperatorConfirmation(ctx context.Context, review OperatorConfirmation) context.Context {
	return context.WithValue(ctx, operatorConfirmationKey{}, review)
}

// WithReviewedOperatorCall carries one exact approval from an existing
// boundary card to the launch site. Its permission cannot be used twice.
func WithReviewedOperatorCall(ctx context.Context, tool, workspace string, args map[string]any) context.Context {
	canonical, err := json.Marshal(args)
	if err != nil {
		return ctx
	}
	call := &reviewedOperatorCall{tool: tool, workspace: workspace, args: string(canonical)}
	return context.WithValue(ctx, reviewedOperatorCallKey{}, call)
}

func confirmOperatorExecution(ctx context.Context, cfg config.Shell, chat *session.Session, invocation OperatorInvocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !cfg.ConfirmUntrustedOperator() || !chat.ExternalContentSeen() {
		return nil
	}
	if call, _ := ctx.Value(reviewedOperatorCallKey{}).(*reviewedOperatorCall); call != nil &&
		call.tool == invocation.Tool && call.workspace == invocation.Workspace {
		canonical, err := json.Marshal(invocation.Args)
		if err == nil && call.args == string(canonical) && call.used.CompareAndSwap(false, true) {
			return nil
		}
	}
	review, _ := ctx.Value(operatorConfirmationKey{}).(OperatorConfirmation)
	if review == nil {
		return errors.New("your confirmation is required to run this after reading untrusted content")
	}
	if err := review(ctx, invocation); err != nil {
		return err
	}
	return ctx.Err()
}
