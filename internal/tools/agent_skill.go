package tools

import (
	"context"
	"errors"

	"harness/internal/session"
)

type AgentSkill struct {
	Change func(context.Context, *session.Session, string, string, string) (string, string, error)
}

func (AgentSkill) Name() string { return "agent_skill" }

func (AgentSkill) Description() string {
	return "Write a skill you own after finishing work you would repeat or when someone corrects how you do it. Update or delete your own skills by name. Propose replacement instructions for yourself when a lasting change needs approval."
}

func (AgentSkill) Schema() map[string]any {
	return map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{
		"action": map[string]any{"type": "string", "description": "Write or delete an owned skill. Use propose_instructions to ask for approval to replace your instructions.", "enum": []string{"write", "delete", "propose_instructions"}},
		"name":   map[string]any{"type": "string", "description": "Skill name for write or delete."},
		"text":   map[string]any{"type": "string", "description": "Full SKILL.md including name and description, or the full proposed instructions."},
	}}
}

func (t AgentSkill) Call(ctx context.Context, chat *session.Session, args map[string]any) (string, error) {
	result := t.CallDetailed(ctx, chat, args)
	return result.Content, result.Err
}

func (t AgentSkill) CallDetailed(ctx context.Context, chat *session.Session, args map[string]any) CallDetail {
	if t.Change == nil {
		return CallDetail{Err: errors.New("agent skill storage unavailable")}
	}
	name := stringValue(args["name"], "")
	text, path, err := t.Change(ctx, chat, stringValue(args["action"], ""), name, stringValue(args["text"], ""))
	metadata := map[string]any{"agent_skill_text": text}
	if path != "" {
		metadata["agent_skill_name"] = name
	}
	return CallDetail{Content: text, Err: err, Metadata: metadata}
}
