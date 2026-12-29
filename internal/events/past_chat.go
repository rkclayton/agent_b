package events

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"harness/internal/recallquery"
)

// ValidAgentOwnerID checks the immutable identity carried by journal bindings.
func ValidAgentOwnerID(id string) bool {
	digits, ok := strings.CutPrefix(id, "owner_")
	return ok && len(digits) == 32 && strings.Trim(digits, "0123456789abcdef") == ""
}

// PastChatExcerpt contains only visible conversation text and its journal location.
type PastChatExcerpt struct {
	Match     recallquery.Match `json:"-"`
	Timestamp string            `json:"-"`
	Text      string            `json:"quote"`
	Message   string            `json:"message_id"`
	Role      string            `json:"role"`
	Line      int               `json:"line"`
}

// PastChatMatch checks the whole binding history even after finding a match.
func (w *Writers) PastChatMatch(ctx context.Context, id, query, messageID string, allowed func(string) bool, lines ...string) (PastChatExcerpt, bool, error) {
	var match PastChatExcerpt
	if !filepath.IsLocal(id) || filepath.Base(id) != id {
		return match, false, nil
	}
	f, err := os.Open(filepath.Join(w.ChatDir(), id+".jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return match, false, nil
	}
	if err != nil {
		return match, false, err
	}
	defer f.Close()
	// Read access and redaction events before extracting any message text.
	var start, end int64
	suppressed := map[string]bool{}
	bound := false
	reader := bufio.NewReaderSize(f, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return match, false, err
		}
		line, err := reader.ReadBytes('\n')
		if err == io.EOF {
			if len(line) != 0 {
				return match, false, nil
			}
			break
		}
		if err != nil {
			return match, false, err
		}
		end += int64(len(line))
		if bound && !bytes.Contains(line, []byte(SessionCreated)) && !bytes.Contains(line, []byte(SessionUpdated)) && !bytes.Contains(line, []byte(SessionReset)) && !bytes.Contains(line, []byte(MessageUpdated)) && !bytes.Contains(line, []byte(MessageRemoved)) {
			continue
		}
		var e struct {
			Type      string
			SessionID string `json:"session_id"`
			Data      struct {
				ID      string
				Agent   string `json:"agent_id"`
				Owner   string `json:"owner_id"`
				Session struct {
					Agent string `json:"agent_id"`
					Owner string `json:"owner_id"`
				}
			}
		}
		if err := json.Unmarshal(line, &e); err != nil {
			return match, false, err
		}
		if e.SessionID != id {
			continue
		}
		if !bound && (e.Type == MessageAppended || e.Type == SessionUpdated) {
			return match, false, nil
		}
		switch e.Type {
		case SessionCreated, SessionUpdated:
			agent, owner := e.Data.Agent, e.Data.Owner
			if e.Type == SessionCreated {
				agent, owner = e.Data.Session.Agent, e.Data.Session.Owner
			}
			if e.Type == SessionCreated || agent != "" || owner != "" {
				if !ValidAgentOwnerID(owner) || !allowed(owner) {
					return match, false, nil
				}
				if e.Type == SessionCreated {
					bound = true
				}
			}
		case SessionReset:
			start = end
			clear(suppressed)
		case MessageUpdated, MessageRemoved:
			suppressed[e.Data.ID] = true
		}
	}
	if !bound || query == "" {
		return match, bound, nil
	}
	q := recallquery.New(query)
	reader.Reset(io.NewSectionReader(f, start, end-start))
	for {
		if err := ctx.Err(); err != nil {
			return match, false, err
		}
		line, err := reader.ReadBytes('\n')
		if err == io.EOF {
			if len(line) != 0 {
				return match, false, nil
			}
			break
		}
		if err != nil {
			return match, false, err
		}
		if !bytes.Contains(line, []byte(MessageAppended)) {
			continue
		}
		var e struct {
			Type      string
			SessionID string `json:"session_id"`
			TS        string
			Data      MessageAppendData
		}
		if err := json.Unmarshal(line, &e); err != nil {
			return match, false, err
		}
		if e.Type != MessageAppended || e.SessionID != id {
			continue
		}
		for _, m := range []*Message{&e.Data.Message, e.Data.Reply} {
			if m == nil || m.ID == "" || suppressed[m.ID] || (messageID != "" && m.ID != messageID) || (m.Role != "user" && m.Role != "assistant") || m.Category != "history" || m.Elided {
				continue
			}
			if messageID != "" {
				// Reopening a prior quotation requires the original text, never
				// a partial or normalized search match.
				if strings.Contains(m.Content, query) {
					for _, line := range lines {
						if !strings.Contains(m.Content, line) {
							return PastChatExcerpt{}, false, nil
						}
					}
					return PastChatExcerpt{Message: m.ID, Role: m.Role, Text: query}, true, nil
				}
				continue
			}
			score := q.Match(m.Content)
			if score.Score > 0 && score.Score >= match.Match.Score {
				match = excerptAround(m, score.Start)
				match.Timestamp = e.TS
				match.Match = score
			}
		}
	}
	return match, true, nil
}
func excerptAround(m *Message, start int) PastChatExcerpt {
	left := start
	for i := 0; i < 96 && left > 0; i++ {
		_, size := utf8.DecodeLastRuneInString(m.Content[:left])
		left -= size
	}
	right := start
	for i := 0; i < 256 && right < len(m.Content); i++ {
		_, size := utf8.DecodeRuneInString(m.Content[right:])
		right += size
	}
	return PastChatExcerpt{Text: strings.Clone(m.Content[left:right]), Message: m.ID, Role: m.Role, Line: 1 + strings.Count(m.Content[:start], "\n")}
}
