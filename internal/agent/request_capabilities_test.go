package agent

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/hostplatform"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestEffectiveRequestCapabilityMatrix37u(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	connection := cfg.Connections[0]
	registry := tools.New(tools.NewImage(), tools.NewCallService(nil), tools.NewCronjob(nil), tools.NewVisualization(nil), tools.ScheduleState{})
	runner := NewRunner(events.NewBus(), registry, &PromptRenderer{text: "{{workspace}} {{network_boundary}} {{media_capabilities}}"}, nil, func() config.Config { return cfg })
	chat := &session.Session{ID: "fixture-chat", Workspace: "workspace", ToolsEnabled: map[string]bool{
		"image": true, "call_service": true, "visualization": true, "cronjob": true,
	}}
	ordinary := runner.effectiveRequestCapabilities(t.Context(), chat, &connection, cfg, false, false, false, false)
	media := "offline SVG"
	if !hostplatform.Desktop {
		media = "mark up raster images"
	}
	if ordinary.Identity != promptIdentityUser || !slices.Contains(ordinary.names, "cronjob") || slices.Contains(ordinary.names, "schedule_state") ||
		ordinary.references["visualization"] == nil || !strings.Contains(ordinary.guidance, "reference_only") || !strings.Contains(ordinary.Media, media) {
		t.Fatalf("desktop facts disagree with the effective tools: %+v", ordinary.EffectiveRequestFacts)
	}
	offline, _ := json.Marshal(ordinary.references["image"])
	if !strings.Contains(string(offline), `"maximum":1`) || !strings.Contains(string(offline), "locally") {
		t.Fatal("the offline image offer describes a provider or multiple images")
	}

	cfg.Shell.ServiceAccount.Enabled = true
	cfg.Shell.AllowedModelRanges = []string{"203.0.113.0/24"}
	cfg.Approval.Mode = config.ApprovalModeOff
	chat.Unattended = true
	scheduled := runner.effectiveRequestCapabilities(t.Context(), chat, &connection, cfg, true, true, true, true)
	if scheduled.Identity != promptIdentityUnavailable || !scheduled.Unattended ||
		!slices.Contains(scheduled.names, "schedule_state") || slices.Contains(scheduled.names, "cronjob") ||
		!strings.Contains(scheduled.guidance, "Approvals are unavailable") || !strings.Contains(scheduled.guidance, "Routine policy approvals are off") {
		t.Fatalf("unattended scope disagrees with its effective tools: %+v", scheduled.EffectiveRequestFacts)
	}
	if strings.Contains(scheduled.Network, "203.0.113.0") {
		t.Fatal("the request included an unrelated approved range")
	}
	ready := runner.effectiveRequestCapabilities(t.Context(), chat, &connection, cfg, false, false, true, false)
	if ready.Identity != promptIdentityService || !strings.Contains(ready.Network, "approved network ranges") || strings.Contains(ready.Network, "203.0.113.0") {
		t.Fatalf("service scope came from a stale or excessive source: %+v", ready.EffectiveRequestFacts)
	}

	cfg.Shell.OperatorContext = true
	cfg.Images.Provider = "comfyui"
	cfg.Images.ComfyUI.URL = "http://127.0.0.1:1"
	cfg.Images.ComfyUI.Workflow, cfg.Images.ComfyUI.PromptNode, cfg.Images.ComfyUI.OutputNode = "workflow-fixture", "input", "result"
	chat.ParentSessionID, chat.ReadGrant = "fixture-parent", "https://service.example.test"
	helper := runner.effectiveRequestCapabilities(t.Context(), chat, &connection, cfg, false, false, false, false)
	if !helper.Helper || helper.Identity != promptIdentityOverride || !strings.Contains(helper.guidance, "one destination-bound read grant") {
		t.Fatalf("helper role or identity missing: %+v", helper.EffectiveRequestFacts)
	}
	networkImage, _ := json.Marshal(helper.references["image"])
	if !strings.Contains(string(networkImage), `"maximum":4`) ||
		!strings.Contains(string(networkImage), "no image input") || !strings.Contains(string(networkImage), "selected provider") {
		t.Fatal("the provider-backed image offer lacks its current capabilities")
	}
	grant := registry.CompactReference("call_service", helper.references["call_service"], true, connection.Context.NCtx)
	if strings.Contains(grant, "credential_lookup") || strings.Contains(grant, "connector") {
		t.Fatalf("the helper obtained the unscoped tool reference: %s", grant)
	}
	chat.ToolsEnabled["image"] = false
	next := runner.effectiveRequestCapabilities(t.Context(), chat, &connection, cfg, false, false, false, false)
	if slices.Contains(next.names, "image") || next.references["image"] != nil || !strings.Contains(next.Media, "image tool is off") {
		t.Fatal("a prior image offer survived a tool setting change")
	}
}
