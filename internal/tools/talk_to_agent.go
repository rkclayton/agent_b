package tools

import (
	"context"
	"errors"
	"strings"

	"harness/internal/session"
)

// TalkToAgent is item 3cj's one tool. It is offered only while the agent network is on.
type TalkToAgent struct {
	On    func() bool
	Names func() []string
	Send  func(ctx context.Context, chat *session.Session, agent, message string, files []string) (string, error)
}

func (TalkToAgent) Name() string { return "talk_to_agent" }
func (TalkToAgent) Description() string {
	return "Send a message or a job to another agent on this agent_b, with files if it needs them. It works in a chat of its own with its own model and tools, and its reply comes back to this chat as a new message. Send to the same agent again to answer it back."
}
func (t TalkToAgent) DescriptionFor(map[string]bool) string {
	if t.Names == nil {
		return t.Description()
	}
	return t.Description() + " Agents here: " + strings.Join(t.Names(), ", ") + "."
}
func (TalkToAgent) Schema() map[string]any {
	return map[string]any{"type": "object", "required": []string{"agent", "message"}, "additionalProperties": false, "properties": map[string]any{
		"agent":   map[string]any{"type": "string", "description": "The other agent's name."},
		"message": map[string]any{"type": "string", "description": "What to say or ask for, complete on its own: the other agent does not see this chat."},
		"files":   map[string]any{"type": "array", "maxItems": 8, "items": map[string]any{"type": "string"}, "description": "Paths in this chat's folder to send along."},
	}}
}
func (t TalkToAgent) AlwaysAvailable() bool { return t.On != nil && t.On() }

func (t TalkToAgent) Call(ctx context.Context, chat *session.Session, args map[string]any) (string, error) {
	if chat != nil && chat.ParentSessionID != "" {
		return "", errors.New("talk_to_agent is not available to helpers")
	}
	if !t.AlwaysAvailable() || t.Send == nil {
		return "", errors.New("the agent network is off")
	}
	var files []string
	raw, _ := args["files"].([]any)
	for _, value := range raw {
		if path, ok := value.(string); ok && strings.TrimSpace(path) != "" {
			files = append(files, path)
		}
	}
	return t.Send(ctx, chat, strings.TrimSpace(stringValue(args["agent"], "")), strings.TrimSpace(stringValue(args["message"], "")), files)
}
