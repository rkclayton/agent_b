package agent

import (
	"slices"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/hostplatform"
	"harness/internal/session"
	"harness/internal/tools"
)

// CHECK 2: a chat that asks, asks; a chat that skips, does not; a model without
// pictures and a host without capture are not offered the screen picture tool.
func TestScreenPictureIsOfferedOnlyWhereItCanBeUsed(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	connection := cfg.Connections[0]
	registry := tools.New(tools.NewScreenPicture(), tools.NewAsk())
	runner := NewRunner(events.NewBus(), registry, &PromptRenderer{text: "{{workspace}}"}, nil, func() config.Config { return cfg })
	chat := &session.Session{ID: "fixture-chat", Workspace: t.TempDir(), ToolsEnabled: map[string]bool{"screen_picture": true, "ask": true}}

	// A model that does not read pictures is not offered it, whatever the chat enabled.
	connection.ReadsImages = false
	quiet := runner.effectiveRequestCapabilities(t.Context(), chat, &connection, cfg, false, false)
	if slices.Contains(quiet.names, "screen_picture") || quiet.references["screen_picture"] != nil {
		t.Fatal("a model without pictures was offered the screen picture tool")
	}

	// A host without capture (Linux today) is not offered it either; a capturing
	// host offers it to a picture-reading model. The branch runs for real on both
	// platforms: hosted CI exercises the no-capture half on Linux.
	connection.ReadsImages = true
	live := runner.effectiveRequestCapabilities(t.Context(), chat, &connection, cfg, false, false)
	if hostplatform.PocketScreenAvailable() != slices.Contains(live.names, "screen_picture") {
		t.Fatalf("capture available %t, offered names %v", hostplatform.PocketScreenAvailable(), live.names)
	}

	// A chat that asks, asks; a chat that skips, does not.
	cfg.Approval.Mode = config.ApprovalModeAll
	asking := runner.effectiveRequestCapabilities(t.Context(), chat, &connection, cfg, false, false)
	if hostplatform.PocketScreenAvailable() && !strings.Contains(asking.guidance, "screen_picture") {
		t.Fatalf("a chat that asks was not told the tool asks: %q", asking.guidance)
	}
	cfg.Approval.Mode = config.ApprovalModeBoundaryOnly
	skipping := runner.effectiveRequestCapabilities(t.Context(), chat, &connection, cfg, false, false)
	if strings.Contains(skipping.guidance, "Routine policy asks before:") {
		t.Fatalf("a chat that skips was told a tool asks: %q", skipping.guidance)
	}
}