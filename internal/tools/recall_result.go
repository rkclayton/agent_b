package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"
	"unicode/utf8"

	"harness/internal/events"
	"harness/internal/recallquery"
	"harness/internal/session"
)

type resultPage struct {
	UserAttachmentRead bool     `json:"user_attachment_read,omitempty"`
	ID                 string   `json:"id"`
	Outline            string   `json:"outline,omitempty"`
	Page               string   `json:"page,omitempty"`
	Next               int      `json:"next_offset,omitempty"`
	Lines              []string `json:"matching_lines,omitempty"`
	Missing            []string `json:"missing_words,omitempty"`
}

// The public reference contains no filesystem path. Only this chat can resolve it.
func (r *Recall) openResult(ctx context.Context, s *session.Session, id string, args map[string]any) (string, error) {
	name, ref, ok := strings.Cut(id, ":")
	if !ok || name == "" || ref == "" || len(id) > 128 {
		return "", fmt.Errorf("use the tool and message id from the filed result")
	}
	offset, err := historyInteger(args, "offset", 0)
	if err != nil || offset < 0 {
		return "", fmt.Errorf("offset must be a nonnegative integer")
	}
	path, fromUpload := s.FiledResult(ref, name)
	var reader ChatHistoryReader
	if r.record != nil {
		reader = r.record()
	}
	if w, ok := reader.(interface {
		FiledResult(string, string, string) (string, bool)
	}); ok && path == "" {
		path, fromUpload = w.FiledResult(s.ID, ref, name)
	}
	var content string
	var ownRead bool
	var readErr error
	if path != "" {
		var data []byte
		data, readErr = s.ReadRetainedResult(path)
		if readErr == nil {
			content = string(data)
			ownRead = fromUpload && session.IsImmutableResultID(path)
		}
	}
	if w, ok := reader.(*events.Writers); content == "" && ok && w != nil {
		// A cold history index may not include the old chat segment.
		accept := func(m events.Message, _ time.Time) {
			if m.ID == ref && m.Role == "tool" && m.Name == name {
				content = r.RetainedContent(ctx, s, m)
				ownRead = m.UserAttachmentRead && m.Name == "read_file"
			}
		}
		if saved, err := w.ResolveHistory(s.ID, ref); err == nil && saved.Found {
			accept(saved.Message, time.Time{})
		}
		if content == "" {
			if err := w.VisitChatMessages(ctx, s.ID, accept); err != nil {
				return "", fmt.Errorf("read chat journal for %s: %w", id, err)
			}
		}
	} else if content == "" && reader != nil && !ok {
		for start := 0; ; {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			page, err := reader.ReadChatHistory(s.ID, ref, start, 50)
			if errors.Is(err, fs.ErrNotExist) {
				break
			}
			if err != nil {
				return "", fmt.Errorf("read chat journal for %s: %w", id, err)
			}
			for _, m := range page.Entries {
				if m.ID == ref && m.Role == "tool" && m.Name == name {
					content = r.RetainedContent(ctx, s, m)
					ownRead = m.UserAttachmentRead && m.Name == "read_file"
					break
				}
			}
			start += len(page.Entries)
			if content != "" || len(page.Entries) == 0 || start >= page.Total {
				break
			}
		}
	}
	if content == "" {
		if readErr == nil {
			readErr = session.ErrRetainedResultUnavailable
		}
		return "", fmt.Errorf("saved result and chat copy unavailable for %s, repeat %s: %w", id, name, readErr)
	}
	p := resultPage{ID: id, UserAttachmentRead: ownRead}
	if query := strings.TrimSpace(stringValue(args["query"], "")); query != "" {
		q := recallquery.New(query)
		p.Lines = q.Evidence(content)
		match := q.Match(content)
		for i, w := range q.Words {
			if i >= len(match.Found) || !match.Found[i] {
				p.Missing = append(p.Missing, w)
			}
		}
	} else {
		p.Outline = recallquery.Outline(content, 180)
		if offset > len(content) || offset < len(content) && !utf8.RuneStart(content[offset]) {
			return "", fmt.Errorf("offset must start a character in this result")
		}
		end := min(len(content), offset+2048)
		for end < len(content) && !utf8.RuneStart(content[end]) {
			end--
		}
		p.Page = content[offset:end]
		if end < len(content) {
			p.Next = end
		}
	}
	out, err := json.Marshal(p)
	return string(out), err
}
