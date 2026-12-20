//go:build !windows

package runner

import (
	"context"

	"harness/internal/tools"
)

type ToolClient struct{}

func OpenTools(context.Context, Request) (*ToolClient, error) { return nil, unavailable }
func (*ToolClient) Call(context.Context, string, map[string]any) tools.CallOutcome {
	return tools.CallOutcome{Content: unavailable.Error(), FailureClass: tools.FailureInternal}
}
func (*ToolClient) Close() error { return nil }

func (*ToolClient) GrantFolder(string) error { return unavailable }

func (*ToolClient) RevokeFolder(string) error { return unavailable }
