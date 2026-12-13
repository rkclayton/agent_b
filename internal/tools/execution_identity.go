package tools

import "harness/internal/config"

type ExecutionIdentity string

const (
	ExecutionUser        ExecutionIdentity = "current user"
	ExecutionOverride    ExecutionIdentity = "temporary run-as-you"
	ExecutionApproved    ExecutionIdentity = "approved user access"
	ExecutionService     ExecutionIdentity = "service identity"
	ExecutionUnavailable ExecutionIdentity = "service identity unavailable"
	ExecutionUnchecked   ExecutionIdentity = "service identity not yet observed"
)

func ExecutionPosture(settings config.Shell, observed, unavailable bool) ExecutionIdentity {
	switch {
	case settings.OperatorContext:
		return ExecutionOverride
	case !settings.ServiceAccount.Enabled:
		return ExecutionUser
	case unavailable:
		return ExecutionUnavailable
	case observed:
		return ExecutionService
	default:
		return ExecutionUnchecked
	}
}

func launchedIdentity(settings config.Shell, service bool) ExecutionIdentity {
	if service {
		return ExecutionService
	}
	if settings.ServiceAccount.Enabled && !settings.OperatorContext {
		return ExecutionApproved
	}
	return ExecutionPosture(settings, false, false)
}

func identifyExecution(detail *CallDetail, actor ExecutionIdentity) {
	if actor == "" {
		return
	}
	if detail.Metadata == nil {
		detail.Metadata = make(map[string]any, 1)
	}
	detail.Metadata["execution_identity"] = string(actor)
}
