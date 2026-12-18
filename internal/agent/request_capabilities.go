package agent

import (
	"context"
	"slices"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

type promptIdentity = tools.ExecutionIdentity

const (
	promptIdentityUser        = tools.ExecutionUser
	promptIdentityOverride    = tools.ExecutionOverride
	promptIdentityService     = tools.ExecutionService
	promptIdentityUnavailable = tools.ExecutionUnavailable
	promptIdentityUnchecked   = tools.ExecutionUnchecked
)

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

func (r *Runner) observeRequestIdentity(settings config.Shell, chat *session.Session, runID string) (observed, unavailable bool) {
	if !settings.ServiceAccount.Enabled || settings.OperatorContext {
		return false, false
	}
	if err := r.tools.PreflightServiceIdentity(); err != nil {
		if r.identityInvitation.CompareAndSwap(false, true) {
			r.bus.Publish(events.New(events.ServiceIdentityUnavailable, chat.ID, runID, serviceIdentityUnavailableData(err.Error())))
		}
		return true, true
	}
	return true, false
}

func (r *Runner) effectiveRequestCapabilities(ctx context.Context, chat *session.Session, connection *config.Connection, settings config.Config, scheduled, ownedState, observedIdentity, missingIdentity bool) effectiveRequestCapabilities {
	workspace, _ := chat.WorkspaceLocation()
	enabled := chat.EnabledTools()
	if scheduled {
		delete(enabled, "cronjob")
	}
	if ownedState {
		enabled["schedule_state"] = true
	}
	names := r.tools.Names(enabled)
	for _, name := range names {
		enabled[name] = true
	}
	identity := tools.ExecutionPosture(settings.Shell, observedIdentity, missingIdentity)
	facts := EffectiveRequestFacts{
		At: r.prompt.calendarTime(), Workspace: workspace, Identity: identity,
		Media:    session.MediaCapabilities(settings, connection, enabled),
		Approval: settings.Approval.Mode, Scheduled: scheduled,
		Unattended: r.gate.unattended(chat),
		Helper:     chat.ParentSessionID != "",
	}
	switch identity {
	case promptIdentityService:
		facts.Network = "Network boundary: commands under the service identity use loopback, the configured model server and approved network ranges. Direct HTTP tools apply their own destination and credential checks."
	case promptIdentityOverride:
		facts.Network = "The temporary run-as-you override uses the user's operating-system access for shell and files. Other grants and credential checks still apply."
	case promptIdentityUnavailable:
		facts.Network = "The service identity is unavailable. Actions that depend on it need repaired setup or an authorized identity change."
	}
	schemas := r.tools.Schemas(enabled, connection.Context.NCtx)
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
		capabilities.guidance = r.scheduledGuidanceFor(ctx, chat, names, missingIdentity, settings)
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
	} else if facts.Approval == config.ApprovalModeOff {
		lines = append(lines, "Routine policy approvals are off; folder, credential and operating-system access still apply.")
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
