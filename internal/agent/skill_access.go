package agent

import (
	"context"
	"strings"

	"harness/internal/config"
	"harness/internal/session"
)

type skillAccessKey struct{}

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
