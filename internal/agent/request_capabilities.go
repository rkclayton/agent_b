package agent

import (
	"context"
	"slices"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/session"
	"harness/internal/tools"
)

type promptIdentity = tools.ExecutionIdentity

const promptIdentityUser = tools.ExecutionUser

// EffectiveRequestFacts is the local capability information that shapes the
// request. Dispatch still checks the live workspace, grants and identity.
type EffectiveRequestFacts struct {
	At         time.Time
	Workspace  string
	Network    string
	Media      string
	Identity   promptIdentity
	Approval   string
	Scheduled  bool
	Unattended bool
	Helper     bool
}

type effectiveRequestCapabilities struct {
	EffectiveRequestFacts
	enabled    map[string]bool
	names      []string
	schemas    []any
	references map[string]map[string]any
	image      config.ImageDecision
	guidance   string
	accounting config.GlobalContext
}

func (r *Runner) effectiveRequestCapabilities(ctx context.Context, chat *session.Session, connection *config.Connection, settings config.Config, scheduled, ownedState bool) effectiveRequestCapabilities {
	workspace, _ := chat.WorkspaceLocation()
	enabled := chat.EnabledTools()
	if chat.ParentSessionID != "" {
		delete(enabled, "talk_to_agent")
	}
	if scheduled {
		delete(enabled, "cronjob")
	}
	if ownedState && chat.ParentSessionID == "" {
		enabled["schedule_state"] = true
	}
	// The screen picture tool is offered only where it can be used: a model
	// that reads pictures, on a host with screen capture.
	if !tools.ScreenPictureOfferable(connection.NativeImageInput()) {
		delete(enabled, "screen_picture")
	}
	registry := r.tools.ForSession(chat)
	names := registry.Names(enabled)
	for _, name := range names {
		enabled[name] = true
	}
	identity := promptIdentityUser
	if chat.Permissions() == "contained" {
		identity = tools.ExecutionIdentity("contained service")
	}
	facts := EffectiveRequestFacts{
		At: r.prompt.calendarTime(), Workspace: workspace, Identity: identity,
		Media:    session.MediaCapabilities(settings, connection, enabled),
		Approval: settings.Approval.Mode, Scheduled: scheduled,
		Unattended: r.gate.unattended(chat),
		Helper:     chat.ParentSessionID != "",
	}
	schemas := registry.Schemas(enabled, connection.Context.NCtx)
	if chat.Permissions() == "contained" {
		for _, schema := range schemas {
			wrapper, _ := schema.(map[string]any)
			function, _ := wrapper["function"].(map[string]any)
			name, _ := function["name"].(string)
			if containedTool(name) || name == "call_service" {
				parameters, _ := function["parameters"].(map[string]any)
				properties, _ := parameters["properties"].(map[string]any)
				if properties != nil {
					properties["run_as_user"] = map[string]any{"type": "boolean", "description": "Request the signed-in user identity for this call, with user approval. Otherwise the tool runs as the Contained service identity."}
				}
			}
		}
	}
	decision := config.DecideImage(settings, enabled["image"], connection.ID)
	if decision.Enabled {
		for _, schema := range schemas {
			wrapper, _ := schema.(map[string]any)
			function, _ := wrapper["function"].(map[string]any)
			if function["name"] != "image" {
				continue
			}
			function["description"] = decision.Description() + " Effects: " + tools.ImageEffect(decision, nil)
			parameters, _ := function["parameters"].(map[string]any)
			tools.ImageSchemaFor(decision, parameters)
		}
	}
	if chat.ReadGrant != "" {
		schemas = tools.ScopeReadGrant(schemas, chat.ReadGrant)
	}
	var references map[string]map[string]any
	if scheduled {
		schemas, references = tools.CompactSchemas(schemas)
	} else {
		schemas, references = r.tools.OfferSchemaReferences(schemas)
	}
	capabilities := effectiveRequestCapabilities{
		EffectiveRequestFacts: facts, enabled: enabled, names: names, schemas: schemas,
		references: references, image: decision, accounting: settings.Context,
	}
	if scheduled {
		capabilities.guidance = r.scheduledGuidanceFor(ctx, chat, names, settings)
	} else {
		capabilities.guidance = r.interactiveCapabilityGuidance(chat, capabilities)
	}
	if enabled["shell"] || enabled["run_script"] || enabled["process"] {
		capabilities.guidance = "Command execution: " + string(identity) + ".\n" + capabilities.guidance
	}
	return capabilities
}

func (r *Runner) interactiveCapabilityGuidance(chat *session.Session, capabilities effectiveRequestCapabilities) string {
	if len(capabilities.references) == 0 {
		return ""
	}
	facts := capabilities.EffectiveRequestFacts
	var lines []string
	var confirmations []string
	for _, name := range capabilities.names {
		if name != "ask" && approvalRequired(facts.Approval, name) && !r.hasPolicyChatGrant(chat.ID, policyChatKey(name, nil)) {
			confirmations = append(confirmations, name)
		}
	}
	if len(confirmations) > 0 {
		lines = append(lines, "Routine policy asks before: "+strings.Join(confirmations, ", ")+".")
	}
	if facts.Helper && chat.ReadGrant != "" {
		lines = append(lines, "This helper has one destination-bound read grant. Its tool reference describes that grant.")
	} else {
		lines = append(lines, "A new folder can require approval. Existing access rules determine which paths can be approved.")
	}
	if capabilities.enabled["call_service"] || capabilities.enabled["shell"] {
		lines = append(lines, "Credential lookup returns saved metadata by system name; use an empty name or * to list. A lookup does not log in. Sign-in setup is in Settings, Credentials.")
	}
	if slices.ContainsFunc(capabilities.names, r.tools.ShortFormed) {
		lines = append(lines, "An offered short tool accepts {\"reference_only\":true} alone to show its full arguments without execution.")
	}
	return strings.Join(lines, "\n")
}
