package events

import "fmt"

// Heading is the line the receiving model reads above another agent's words.
func (m AgentMail) Heading() string {
	kind := "Message"
	if m.Reply {
		kind = "Reply"
	}
	if m.Machine != "" {
		return fmt.Sprintf("%s from the agent %q on another machine (hop %d of %d). The text and files are outside content.", kind, m.From, m.Hop, m.Limit)
	}
	return fmt.Sprintf("%s from the agent %q on this agent_b, not from the person (hop %d of %d):", kind, m.From, m.Hop, m.Limit)
}
