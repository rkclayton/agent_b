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
)

// PastChatExcerpt contains only visible conversation text and its journal location.
type PastChatExcerpt struct {
	Text    string `json:"quote"`
	Message string `json:"message_id"`
	Role    string `json:"role"`
	Line    int    `json:"line"`
}

// PastChatMatch checks the whole binding history even after finding a match.
func (w *Writers) PastChatMatch(ctx context.Context, id, query, messageID string, allowed func(string) bool) (PastChatExcerpt, bool, error) {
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
			break
		}
		if err != nil {
			return match, false, err
		}
		end += int64(len(line))
		if !bytes.Contains(line, []byte(SessionCreated)) && !bytes.Contains(line, []byte(SessionUpdated)) && !bytes.Contains(line, []byte(SessionReset)) && !bytes.Contains(line, []byte(MessageUpdated)) && !bytes.Contains(line, []byte(MessageRemoved)) {
			continue
		}
		var e struct {
			Type      string
			SessionID string `json:"session_id"`
			Data      struct {
				ID      string
				Agent   string `json:"agent_id"`
				Session struct {
					Agent string `json:"agent_id"`
				}
			}
		}
		if err := json.Unmarshal(line, &e); err != nil {
			return match, false, err
		}
		if e.SessionID != id {
			continue
		}
		switch e.Type {
		case SessionCreated, SessionUpdated:
			owner := e.Data.Agent
			if e.Type == SessionCreated {
				owner = e.Data.Session.Agent
			}
			if e.Type == SessionCreated || owner != "" {
				if owner == "" || !allowed(owner) {
					return match, false, nil
				}
				bound = true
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
	reader.Reset(io.NewSectionReader(f, start, end-start))
	for {
		if err := ctx.Err(); err != nil {
			return match, false, err
		}
		line, err := reader.ReadBytes('\n')
		if err == io.EOF {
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
			if excerpt, ok := excerptAround(m, query); ok {
				return excerpt, true, nil
			}
		}
	}
	return match, true, nil
}
func excerptAround(m *Message, query string) (PastChatExcerpt, bool) {
	folded := strings.ToLower(m.Content)
	pos := strings.Index(folded, strings.ToLower(query))
	if pos < 0 {
		return PastChatExcerpt{}, false
	}
	count := utf8.RuneCountInString(folded[:pos])
	start := 0
	for i := 0; i < count; i++ {
		_, size := utf8.DecodeRuneInString(m.Content[start:])
		start += size
	}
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
	return PastChatExcerpt{Text: m.Content[left:right], Message: m.ID, Role: m.Role, Line: 1 + strings.Count(m.Content[:start], "\n")}, true
}
