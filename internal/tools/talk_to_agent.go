package tools

import (
	"context"
	"errors"
	"strings"

	"harness/internal/session"
)

type followUpKey struct{}
type agentReceiptKey struct{}

func RecordAgentDelivery(ctx context.Context, id, title string) {
	if data, ok := ctx.Value(agentReceiptKey{}).(map[string]any); ok {
		data["to_chat"] = id
		data["to_title"] = title
	}
}

func (t TalkToAgent) CallDetailed(ctx context.Context, chat *session.Session, args map[string]any) CallDetail {
	data := map[string]any{}
	text, err := t.Call(context.WithValue(ctx, agentReceiptKey{}, data), chat, args)
	return CallDetail{Content: text, Err: err, Metadata: data}
}

func AgentFollowUp(ctx context.Context) bool { return ctx.Value(followUpKey{}) == true }

// TalkToAgent is item 3cj's one tool. It is offered only while the agent network is on.
type TalkToAgent struct {
	On       func() bool
	Names    func() []string
	Machines func() []string
	Cards    func() (string, error)
	Send     func(ctx context.Context, chat *session.Session, agent, message string, files []string) (string, error)
}

func (TalkToAgent) Name() string { return "talk_to_agent" }
func (TalkToAgent) Description() string {
	return "Send another agent a job with optional files. Its reply comes here. After a reply, a new request starts a fresh chat unless follow_up is true."
}
func (t TalkToAgent) DescriptionFor(map[string]bool) string {
	desc := t.Description()
	if t.Names != nil {
		if names := t.Names(); len(names) > 0 {
			desc += " Agents here: " + strings.Join(names, ", ") + "."
		}
	}
	if t.Machines != nil {
		if names := t.Machines(); len(names) > 0 {
			desc += " Machines: " + strings.Join(names, ", ") + ". Ask for cards to choose a machine when local resources are missing. Use a machine name for its default agent or Coder on Desktop. When files are there, name the place and have the work done there. Send files only when small or absent there."
		}
	}
	return desc
}
func (t TalkToAgent) Schema() map[string]any {
	schema := map[string]any{"type": "object", "required": []string{"agent", "message"}, "additionalProperties": false, "properties": map[string]any{
		"follow_up": map[string]any{"type": "boolean", "description": "Continue the last job after its reply."},
		"agent":     map[string]any{"type": "string", "description": "The other agent's name."},
		"message":   map[string]any{"type": "string", "description": "What to say or ask for, complete on its own: the other agent does not see this chat."},
		"files":     map[string]any{"type": "array", "maxItems": 8, "items": map[string]any{"type": "string"}, "description": "Paths in this chat's folder to send along."},
	}}
	if t.Machines != nil && len(t.Machines()) > 0 {
		delete(schema, "required")
		schema["properties"].(map[string]any)["cards"] = map[string]any{"type": "boolean", "description": "Set true by itself to list machine capabilities."}
	}
	return schema
}
func (t TalkToAgent) AlwaysAvailable() bool { return t.On != nil && t.On() }

func (t TalkToAgent) Call(ctx context.Context, chat *session.Session, args map[string]any) (string, error) {
	if chat != nil && chat.ParentSessionID != "" {
		return "", errors.New("talk_to_agent is not available to helpers")
	}
	if !t.AlwaysAvailable() || t.Send == nil {
		return "", errors.New("the agent network is off")
	}
	if args["cards"] == true && t.Cards != nil {
		return t.Cards()
	}
	var files []string
	raw, _ := args["files"].([]any)
	for _, value := range raw {
		if path, ok := value.(string); ok && strings.TrimSpace(path) != "" {
			files = append(files, path)
		}
	}
	return t.Send(context.WithValue(ctx, followUpKey{}, args["follow_up"] == true), chat, strings.TrimSpace(stringValue(args["agent"], "")), strings.TrimSpace(stringValue(args["message"], "")), files)
}
