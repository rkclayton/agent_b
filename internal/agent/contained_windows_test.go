//go:build windows

package agent

import (
	"context"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

type containedFallbackProbe struct{ calls int }

func (*containedFallbackProbe) Name() string           { return "shell" }
func (*containedFallbackProbe) Description() string    { return "test" }
func (*containedFallbackProbe) Schema() map[string]any { return map[string]any{"type": "object"} }
func (p *containedFallbackProbe) Call(context.Context, *session.Session, map[string]any) (string, error) {
	p.calls++
	return "user tool called", nil
}

func TestContainedUnavailableNeverFallsBack(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	probe := &containedFallbackProbe{}
	engine := NewRunner(events.NewBus(), tools.New(probe), nil, nil, func() config.Config { return cfg })
	chat := &session.Session{ID: "contained", Workspace: root + "\\missing", ToolsEnabled: map[string]bool{"shell": true}}
	chat.SetPermissions("contained")
	out := engine.executeTool(t.Context(), chat, "run", "call", "shell", map[string]any{"command": "whoami"})
	if out.OK || probe.calls != 0 || !strings.Contains(out.Content, "Contained unavailable") {
		t.Fatalf("outcome=%+v local calls=%d", out, probe.calls)
	}
}
