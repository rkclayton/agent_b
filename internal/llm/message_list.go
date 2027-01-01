package llm

import (
	"fmt"
	"strings"
)

const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
	RoleHarness   = "harness"
	RoleDeveloper = "developer"
)

const harnessNotePrefix = "[harness note]\n"
const ContinueNote = harnessNotePrefix + "Continue from the recorded context."

// retiredRecoveryNote opens the JSON failure record that older versions wrote into a
// chat. It stays in the journal and is no longer sent.
const retiredRecoveryNote = "Recorded run recovery"

// BuildMessageList is the single normalization and validation boundary for a
// model-facing conversation. Durable journals may retain legacy system notes
// and the harness role; outbound requests never attribute either to the user.
func BuildMessageList(system string, history []Message) ([]Message, error) {
	out, _ := PrepareHistory(history)
	if strings.TrimSpace(system) != "" {
		out = append([]Message{{Role: RoleSystem, Content: system}}, out...)
	}
	if err := ValidateMessageList(out); err != nil {
		return nil, err
	}
	return out, nil
}

// AbortRecordPrefix opens the harness's record of a stopped run. That record is
// written after whatever the stopped request already sent, so it stays in place.
const AbortRecordPrefix = "[HARNESS ABORT RECORD"

// PrepareHistory gives every note a request position that depends only on what
// precedes it in the journal, so a message the server has already been sent is sent
// again byte for byte and a new request only adds to the end (item 35b):
//   - notes that directly follow a user message are sent just before it; they are
//     journaled with that message, before it is first sent (the prior-run line, the
//     run's recovery record);
//   - notes that directly follow a tool message are added to its content; they are
//     journaled with that result, before it is first sent;
//   - abort records and every other note stay where they are.
//
// A request never ends with a note, which a server would continue as the model's own
// words: one that would ends with the request-only continuation message, as a history
// with no user message does. The index map keeps token accounting aligned; -1 is that
// continuation message. Journal records are never changed.
func PrepareHistory(history []Message) ([]Message, []int) {
	originalLen := len(history)
	hasUser := false
	for _, m := range history {
		if m.Role == RoleUser || m.Role == RoleDeveloper && m.Content == ContinueNote {
			hasUser = true
			break
		}
	}
	if !hasUser {
		history = append(append([]Message(nil), history...), Message{Role: RoleDeveloper, Content: ContinueNote})
	}
	note := func(m Message) bool { return m.Role == RoleHarness || m.Role == RoleSystem }
	movable := func(m Message) bool {
		text, _ := m.Content.(string)
		return note(m) && !strings.HasPrefix(text, AbortRecordPrefix)
	}
	retired := func(m Message) bool {
		text, _ := m.Content.(string)
		return note(m) && strings.HasPrefix(text, retiredRecoveryNote)
	}
	render := func(m Message) Message {
		m.Role = RoleDeveloper
		m.Content = harnessNotePrefix + plainPriorRunNote(fmt.Sprint(m.Content))
		return m
	}
	out := make([]Message, 0, len(history)+1)
	order := make([]int, 0, len(history)+1)
	emit := func(m Message, index int) {
		if index == originalLen {
			index = -1
		}
		out, order = append(out, m), append(order, index)
	}
	for i := 0; i < len(history); i++ {
		m := history[i]
		// An answer following a standalone note was generated with ContinueNote
		// at the end of its request. Keep that position on every later turn.
		if last := len(out) - 1; m.Role == RoleAssistant && last >= 0 && out[last].Role == RoleDeveloper && out[last].Content != ContinueNote {
			emit(Message{Role: RoleDeveloper, Content: ContinueNote}, originalLen)
		}
		end := i + 1
		for end < len(history) && movable(history[end]) {
			end++
		}
		switch {
		case m.Role == RoleUser && end > i+1:
			for j := i + 1; j < end; j++ {
				if !retired(history[j]) {
					emit(render(history[j]), j)
				}
			}
			emit(m, i)
			i = end - 1
		case m.Role == RoleTool && end > i+1:
			if text, ok := m.Content.(string); ok {
				for j := i + 1; j < end; j++ {
					if !retired(history[j]) {
						text += "\n\n" + render(history[j]).Content.(string)
					}
				}
				m.Content = text
				emit(m, i)
				i = end - 1
			} else {
				emit(m, i)
			}
		case retired(m):
		case note(m):
			emit(render(m), i)
		default:
			emit(m, i)
		}
	}
	if last := len(out) - 1; last >= 0 && out[last].Role == RoleDeveloper && out[last].Content != ContinueNote {
		emit(Message{Role: RoleDeveloper, Content: ContinueNote}, originalLen)
	}
	return out, order
}

func plainPriorRunNote(text string) string {
	switch {
	case strings.HasPrefix(text, "The prior run ended with length:"):
		return "The prior run was cut off for length."
	case strings.HasPrefix(text, "The prior run ended with aborted") || text == "The prior run ended because you stopped it.":
		return "The prior run was stopped by you."
	case strings.HasPrefix(text, "The prior run ended because the model server ") || strings.HasPrefix(text, "The prior run ended with model unreachable:"):
		return "The prior run ended because the server was unreachable."
	}
	return text
}

func ValidateMessageList(messages []Message) error {
	seenUser := false
	callIDs := map[string]bool{}
	for index, message := range messages {
		switch message.Role {
		case RoleSystem:
			if index != 0 {
				return fmt.Errorf("message-list rule system-first failed at message index %d", index)
			}
		case RoleDeveloper:
			seenUser = seenUser || message.Content == ContinueNote
		case RoleUser:
			seenUser = true
		case RoleAssistant:
			for _, call := range message.ToolCalls {
				if call.ID != "" {
					callIDs[call.ID] = true
				}
			}
		case RoleTool:
			if message.ToolCallID == "" || !callIDs[message.ToolCallID] {
				return fmt.Errorf("message-list rule tool-result-after-call failed at message index %d", index)
			}
			delete(callIDs, message.ToolCallID)
		default:
			return fmt.Errorf("message-list rule known-role failed at message index %d: %q", index, message.Role)
		}
	}
	if !seenUser {
		return fmt.Errorf("message-list rule user-turn failed at message index %d: no user turn is present", len(messages))
	}
	return nil
}
