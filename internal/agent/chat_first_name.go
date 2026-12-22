package agent

import (
	"context"
	"strings"
	"time"
	"unicode"

	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
)

const firstNameMaxWords = 6

// chatNameTokens leaves room for a thinking model's thought before the name: with 96 the thought
// used them all and the reply came back empty (item 3cc).
const chatNameTokens = 1024
const chatNameInstruction = "Name this chat in five words or fewer. Return plain text only."

// firstMessageName derives the name a chat takes from its first operator
// message. It returns "" when the message carries no words at all, which leaves
// the chat unnamed rather than naming it something meaningless.
func firstMessageName(text string) string {
	clause := firstClause(text)
	words := strings.Fields(clause)
	if len(words) > firstNameMaxWords {
		words = words[:firstNameMaxWords]
	}
	for index, word := range words {
		words[index] = strings.TrimFunc(word, func(r rune) bool {
			return unicode.IsPunct(r) || unicode.IsSymbol(r)
		})
	}
	kept := words[:0]
	for _, word := range words {
		if word != "" {
			kept = append(kept, word)
		}
	}
	name := strings.Join(kept, " ")
	if len([]rune(name)) > 80 {
		name = strings.TrimSpace(string([]rune(name)[:80]))
	}
	return name
}

// firstClause cuts at the first mark that ends a thought. A decimal point or a
// mark inside a word - "", "fix the bug in user.go" - is not one of them,
// so a clause is cut only where the mark is followed by space or by nothing.
func firstClause(text string) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	for index, r := range runes {
		if !strings.ContainsRune(".!?,;:", r) && r != '—' && r != '–' {
			continue
		}
		if index == 0 {
			continue
		}
		if index+1 < len(runes) && !unicode.IsSpace(runes[index+1]) {
			continue
		}
		return string(runes[:index])
	}
	// A line break ends a thought as surely as a full stop.
	if cut := strings.IndexAny(text, "\r\n"); cut >= 0 {
		return text[:cut]
	}
	return text
}

// nameFromFirstMessage gives a chat its name when it has none and the operator
// has just spoken for the first time. A pinned name - one the operator typed
// himself - is never touched, and neither is a name already given.
func (r *Runner) nameFromFirstMessage(item *session.Session, text string) {
	if r.renameSession == nil {
		return
	}
	if label, allowed := item.AutomaticName(); !allowed || strings.TrimSpace(label) != "" {
		return
	}
	name := firstMessageName(text)
	if name == "" {
		return
	}
	_ = r.renameSession(item.ID, name, "c")
}

func firstTitleConnection(snapshot session.Snapshot, userMessageID, source string) string {
	if snapshot.Role != "b" || snapshot.NamePinned || snapshot.Origin == "scheduled" || source == "scheduled" {
		return ""
	}
	if userMessageID != "" && snapshot.TitleRetry {
		return snapshot.ConnectionID
	}
	if snapshot.ModelTurns > 0 {
		return ""
	}
	for _, message := range snapshot.Messages {
		if message.Role == llm.RoleUser {
			if message.ID == userMessageID {
				return snapshot.ConnectionID
			}
			break
		}
	}
	return ""
}

func (r *Runner) nameAfterReply(item *session.Session, runID, connectionID, user, reply string) {
	if _, allowed := item.AutomaticName(); !allowed {
		return
	}
	if strings.TrimSpace(user) == "" || strings.TrimSpace(reply) == "" {
		return
	}
	started := time.Now()
	record := func(outcome, reason, name string) {
		item.SetTitleRetry(outcome == "failed")
		r.bus.Publish(events.New(events.ChatNamed, item.ID, runID, map[string]any{"outcome": outcome, "reason": reason, "name": name, "duration_ms": time.Since(started).Milliseconds()}))
	}
	connection, ok := r.connection(connectionID)
	if !ok {
		record("failed", "connection_unavailable", "")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	response, err := llm.New(connection).Chat(ctx, llm.Request{Messages: []llm.Message{
		{Role: llm.RoleSystem, Content: chatNameInstruction},
		{Role: llm.RoleUser, Content: "Message:\n" + user + "\n\nReply:\n" + reply},
	}, MaxTokens: chatNameTokens})
	if err != nil {
		reason := "request_failed"
		if ctx.Err() == context.DeadlineExceeded {
			reason = "timeout"
		}
		record("failed", reason, "")
		return
	}
	line, _, _ := strings.Cut(strings.TrimSpace(response.Content), "\n")
	name := strings.TrimSpace(strings.Trim(line, "`\"'"))
	if strings.EqualFold(name, "null") || firstMessageName(name) == "" {
		record("failed", "empty_or_unusable_title", "")
		return
	}
	words := strings.Fields(name)
	name = strings.Join(words[:min(len(words), 5)], " ")
	runes := []rune(name)
	name = strings.TrimSpace(string(runes[:min(len(runes), 80)]))
	if _, allowed := item.AutomaticName(); !allowed {
		record("skipped", "chat_renamed_or_closed", "")
		return
	}
	if err := r.renameSession(item.ID, name, "c"); err != nil {
		record("failed", "rename_failed", "")
		return
	}
	if _, allowed := item.AutomaticName(); !allowed {
		record("skipped", "chat_renamed_or_closed", "")
		return
	}
	record("named", "", name)
}
