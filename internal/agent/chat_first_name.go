package agent

import (
	"context"
	"path/filepath"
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

// JobName uses the same provisional title as an ordinary chat.
func JobName(text string) string { return firstMessageName(text) }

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
	_ = r.renameSession(item.ID, name, session.FirstMessageNameAuthor)
}

func firstTitleConnection(snapshot session.Snapshot, source string) string {
	if snapshot.Role != "b" || snapshot.NamePinned || snapshot.Closed || snapshot.Origin == "scheduled" || source == "scheduled" {
		return ""
	}
	if snapshot.NameProvisional || snapshot.TitleRetry || strings.TrimSpace(snapshot.Label) == "" {
		return snapshot.ConnectionID
	}
	return ""
}

func (r *Runner) nameAfterReply(parent context.Context, item *session.Session, runID, connectionID, user, reply string) {
	if _, allowed := item.AutomaticName(); !allowed {
		return
	}
	if strings.TrimSpace(reply) == "" {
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
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	topic := "Message:\n" + user + "\n\n"
	if len(strings.Fields(user)) < 2 {
		topic = ""
		if workspace, scratch := item.WorkspaceLocation(); !scratch && workspace != "" {
			topic = "Folder:\n" + filepath.Base(workspace) + "\n\n"
		}
	}
	client := llm.New(connection)
	request := llm.Request{Messages: []llm.Message{
		{Role: llm.RoleSystem, Content: chatNameInstruction},
		{Role: llm.RoleUser, Content: topic + "Reply:\n" + reply},
	}, MaxTokens: chatNameTokens}
	response, err := client.Chat(ctx, request)
	// Some servers return a null final message, or spend the entire output
	// allowance thinking. Retry once inside the same naming deadline.
	if err == nil && strings.TrimSpace(response.Content) == "" && ctx.Err() == nil && (response.ContentNull || response.Reasoning != "" || response.Usage.ReasoningTokens > 0 || response.FinishReason == "length") {
		if _, allowed := item.AutomaticName(); !allowed {
			record("skipped", "chat_renamed_or_closed", "")
			return
		}
		request.MaxTokens *= 2
		response, err = client.Chat(ctx, request)
	}
	if err != nil {
		reason := "request_failed"
		if ctx.Err() == context.DeadlineExceeded {
			reason = "timeout"
		} else if ctx.Err() == context.Canceled {
			reason = "canceled"
		}
		record("failed", reason, "")
		return
	}
	line, _, _ := strings.Cut(strings.TrimSpace(response.Content), "\n")
	name := strings.TrimSpace(strings.Trim(line, "`\"'"))
	if strings.EqualFold(name, "null") || firstMessageName(name) == "" {
		reason := "unusable_title"
		switch {
		case response.FinishReason == "length":
			reason = "title_output_limit"
		case response.Reasoning != "" || response.Usage.ReasoningTokens > 0:
			reason = "title_reasoning_only"
		case response.ContentNull:
			reason = "title_null"
		case name == "":
			reason = "title_empty"
		}
		record("failed", reason, "")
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
