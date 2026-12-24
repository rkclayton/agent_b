package tools

import (
	"context"
	"errors"

	"harness/internal/session"
)

type AgentSkill struct {
	Change func(context.Context, *session.Session, string, string, string) (string, string, error)
	// Shared is true while agents may change each other's skills (item 3cj): the call may
	// then name the agent whose skill it is, and says why.
	Shared    func() bool
	ChangeFor func(ctx context.Context, chat *session.Session, action, agent, name, text, why string) (string, string, error)
	// Add raises the install card for the skill folder or ZIP at path.
	Add func(ctx context.Context, chat *session.Session, path string) (string, error)
}

func (t AgentSkill) shared() bool { return t.Shared != nil && t.Shared() }

func (AgentSkill) Name() string { return "agent_skill" }

func (AgentSkill) Description() string {
	return "Write a skill you own after finishing work you would repeat or when someone corrects how you do it. Update or delete your own skills by name. Add a skill folder or ZIP for the user with its absolute path; they see it on a card first. Propose replacement instructions for yourself when a lasting change needs approval."
}

func (t AgentSkill) Schema() map[string]any {
	properties := map[string]any{
		"action": map[string]any{"type": "string", "description": "Write or delete an owned skill. Use add to offer the user a skill folder or ZIP. Use propose_instructions to ask for approval to replace your instructions.", "enum": []string{"write", "delete", "add", "propose_instructions"}},
		"name":   map[string]any{"type": "string", "description": "Skill name for write or delete."},
		"text":   map[string]any{"type": "string", "description": "Full SKILL.md including name and description, or the full proposed instructions."},
		"path":   map[string]any{"type": "string", "description": "For add: the absolute path of the skill folder or ZIP."},
	}
	if t.shared() {
		properties["agent"] = map[string]any{"type": "string", "description": "Another agent on this agent_b whose skill to write or delete. Leave out for your own."}
		properties["why"] = map[string]any{"type": "string", "description": "One sentence on why, shown to the person with the change."}
	}
	return map[string]any{"type": "object", "required": []string{"action"}, "properties": properties}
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
	action, body := stringValue(args["action"], ""), stringValue(args["text"], "")
	var text, path string
	var err error
	if action == "add" {
		if t.Add == nil {
			return CallDetail{Err: errors.New("agent skill storage unavailable")}
		}
		text, err = t.Add(ctx, chat, stringValue(args["path"], ""))
		return CallDetail{Content: text, Err: err}
	}
	if t.ChangeFor != nil && t.shared() && action != "propose_instructions" {
		text, path, err = t.ChangeFor(ctx, chat, action, stringValue(args["agent"], ""), name, body, stringValue(args["why"], ""))
	} else {
		text, path, err = t.Change(ctx, chat, action, name, body)
	}
	metadata := map[string]any{"agent_skill_text": text}
	if path != "" {
		metadata["agent_skill_name"] = name
	}
	return CallDetail{Content: text, Err: err, Metadata: metadata}
}
