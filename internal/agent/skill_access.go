package agent

import (
	"context"
	"regexp"
	"strings"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

var explicitSkillRequest = regexp.MustCompile(`(?im)^\s*(?:please[ \t]+)?(?:use|apply|run|load|read|follow|invoke)[ \t]+(?:the[ \t]+)?(?:["\x60']?skill:/|skill[ \t]+["\x60']?[\pL\pN]|["\x60']?[\pL\pN][\pL\pN_-]*["\x60']?[ \t]+skill\b)`)

type skillAccessKey struct{}

func requestsSkill(text string) bool { return explicitSkillRequest.MatchString(text) }

func requestedRunSkill(messages []events.Message) bool {
	for index := len(messages) - 1; index >= 0; index-- {
		if messages[index].Role == "user" {
			return requestsSkill(messages[index].Content)
		}
	}
	return false
}

func (r *Runner) skillsDisabled(ctx context.Context, chat *session.Session) bool {
	if disabled, set := ctx.Value(skillAccessKey{}).(bool); set {
		return disabled
	}
	return r.cfg().AgentSkillsDisabled(chat.AgentIDCopy())
}

func (r *Runner) skillIndex(chat *session.Session, disabled bool) string {
	if disabled || r.skills == nil {
		return ""
	}
	if owner := chat.OwnerIDCopy(); config.ValidAgentOwnerID(owner) {
		if agent, ok := r.cfg().AgentByOwnerID(owner); ok {
			return r.skills.Index(config.AgentID(agent.Name))
		}
		return ""
	}
	return r.skills.Index(chat.AgentIDCopy())
}

func isSkillReference(path string) bool { return strings.HasPrefix(strings.ToLower(path), "skill:/") }

func (r *Runner) InvalidateSkillCosts() { r.budget.InvalidateToolCosts() }
