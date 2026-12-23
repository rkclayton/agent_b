package agent

import (
	"context"
	"errors"

	"harness/internal/llm"
	"harness/internal/session"
)

const phoneLineInstruction = "Write the one line a phone notification shows about this chat: what the agent needs from the person, or what it finished. At most 80 characters, plain text, no quotes. Leave out secrets, keys, passwords, addresses, people's names, file contents and paths."

// phoneLineContext bounds what of the last message the model is shown.
const phoneLineContext = 2000

// PhoneLine asks the chat's own model for the line a phone alert carries (item 3cm). The caller
// bounds the time and has a line of its own when this fails.
func (r *Runner) PhoneLine(ctx context.Context, item *session.Session, about string) (string, error) {
	snapshot := item.Snapshot()
	connection, ok := r.connection(snapshot.ConnectionID)
	if !ok {
		return "", errors.New("connection unavailable")
	}
	asked, said := "", ""
	for index := len(snapshot.Messages) - 1; index >= 0 && asked == ""; index-- {
		switch message := snapshot.Messages[index]; {
		case message.Role == llm.RoleUser:
			asked = tailRunes(message.Content, phoneLineContext)
		case message.Role == llm.RoleAssistant && said == "":
			said = tailRunes(message.Content, phoneLineContext)
		}
	}
	response, err := llm.New(connection).Chat(ctx, llm.Request{Messages: []llm.Message{
		{Role: llm.RoleSystem, Content: phoneLineInstruction},
		{Role: llm.RoleUser, Content: "Event:\n" + tailRunes(about, phoneLineContext) + "\n\nThe person asked:\n" + asked + "\n\nThe agent's last message:\n" + said},
	}, MaxTokens: chatNameTokens})
	if err != nil {
		return "", err
	}
	return response.Content, nil
}

func tailRunes(text string, limit int) string {
	runes := []rune(text)
	return string(runes[max(0, len(runes)-limit):])
}
