package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/session"
)

// ChatHistoryReader reads this chat's retained journal; item 2wd moved it here
// when `chat_history` merged into `recall`.
type ChatHistoryReader interface {
	ReadChatHistory(sessionID, query string, offset, limit int) (events.ChatHistoryResult, error)
}

type Recall struct {
	registry *session.Registry
	memory   *memory.Manager
	record   func() ChatHistoryReader
	config   func() config.Config
}

func NewRecall(manager *memory.Manager, record func() ChatHistoryReader) *Recall {
	return &Recall{memory: manager, record: record}
}
func (r *Recall) SetRegistry(registry *session.Registry)  { r.registry = registry }
func (r *Recall) SetConfig(snapshot func() config.Config) { r.config = snapshot }
func (*Recall) Name() string                              { return "recall" }
func (*Recall) Description() string {
	return "A detail from earlier in this chat or your saved notes is not in front of you — a path, a decision, an error message. Find it here instead of guessing. Search earlier chats by phrase. Archived chats are excluded by default. If nothing matches or the user insists, offer to search the archive. Include it when asked."
}
func (*Recall) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"name":    map[string]any{"type": "string", "description": "Open the full stored record with this exact name."},
			"query":   map[string]any{"type": "string", "description": "A word or phrase from the detail you need, found case-insensitively in eligible chat history, records and your saved notes. To list every saved note instead, send only limit."},
			"offset":  map[string]any{"type": "integer", "minimum": 0, "description": "Zero-based matching result offset."},
			"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "description": "Results to return; defaults to 20."},
			"archive": map[string]any{"type": "boolean", "description": "Include archived chats when the user asks."},
			"history": map[string]any{"type": "string", "description": "Return the dated revisions for one saved note reference."},
		},
		"additionalProperties": false,
		// item 351: an empty call is not offered; listing every note is sent as limit
		"minProperties": 1,
	}
}

func messageAuthor(role string) string {
	switch role {
	case "assistant":
		return "agent"
	case "user":
		return "user"
	case "tool":
		return "tool"
	default:
		return "harness"
	}
}

type recallEntry struct {
	Author     string                  `json:"author,omitempty"`
	ChatID     string                  `json:"chat_id,omitempty"`
	Created    string                  `json:"created,omitempty"`
	Untrusted  bool                    `json:"untrusted,omitempty"`
	Title      string                  `json:"title,omitempty"`
	Date       string                  `json:"date,omitempty"`
	Historical *events.PastChatExcerpt `json:"historical_evidence,omitempty"`
	Source     string                  `json:"source"`
	Layer      string                  `json:"layer,omitempty"`
	Note       string                  `json:"note,omitempty"`
	Message    *events.Message         `json:"message,omitempty"`
	Reference  string                  `json:"reference,omitempty"`
	Subject    string                  `json:"subject,omitempty"`
	Fact       string                  `json:"fact,omitempty"`
	Scope      string                  `json:"scope,omitempty"`
	Store      string                  `json:"store,omitempty"`
}

func (r *Recall) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	owner := s.OwnerIDCopy()
	if name, ok := args["name"].(string); ok {
		offset, err := historyInteger(args, "offset", 0)
		if err != nil {
			return "", err
		}
		page, err := r.memory.OpenRecord(owner, s.MemoryFolder(), name, int64(offset))
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(page)
		return string(data), err
	}
	_, hasQuery := args["query"]
	_, hasOffset := args["offset"]
	_, hasLimit := args["limit"]
	history := strings.TrimSpace(stringValue(args["history"], ""))
	facts, err := r.memory.Facts(owner, s.Workspace, history != "")
	if err != nil {
		return "", err
	}
	if history != "" {
		for _, fact := range facts {
			if fact.Reference == history {
				data, err := json.Marshal(fact)
				return string(data), err
			}
		}
		return "", memory.ErrNoteNotFound
	}
	if !hasQuery && !hasOffset && !hasLimit {
		return allNotes(facts), nil
	}
	query, _ := args["query"].(string)
	query = strings.TrimSpace(query)
	offset, err := historyInteger(args, "offset", 0)
	if err != nil {
		return "", err
	}
	if offset < 0 {
		return "", fmt.Errorf("offset must be at least zero")
	}
	limit, err := historyInteger(args, "limit", 20)
	if err != nil {
		return "", err
	}
	limit = min(max(limit, 1), 50)
	notes := append(matchingNotes("folder", facts, query), matchingNotes("agent", facts, query)...)
	// This chat's record comes first, then saved notes; each newest first.
	var reader ChatHistoryReader
	if r.record != nil {
		reader = r.record()
	}
	chat, err := chatTotal(reader, s.ID, query)
	if err != nil {
		return "", err
	}
	entries := []recallEntry{}
	if high := min(chat, offset+limit); offset < high {
		read, err := reader.ReadChatHistory(s.ID, query, chat-high, high-offset)
		if err != nil {
			return "", err
		}
		title, _ := s.AutomaticName()
		date := ""
		if !s.CreatedAt.IsZero() {
			date = s.CreatedAt.Format(time.DateOnly)
		}
		for index := len(read.Entries) - 1; index >= 0; index-- {
			message := read.Entries[index]
			message.Content = r.RetainedContent(ctx, s, message)
			entries = append(entries, recallEntry{Source: "chat", Author: messageAuthor(message.Role), Title: title, Date: date, Message: &message})
		}
	}
	for index := max(0, offset-chat); index < len(notes) && len(entries) < limit; index++ {
		entries = append(entries, notes[index])
	}
	records, totalRecords, err := r.memory.SearchRecords(owner, s.MemoryFolder(), query, max(0, offset-chat-len(notes)), limit-len(entries))
	if err != nil {
		return "", err
	}
	for _, rec := range records {
		entries = append(entries, recallEntry{Source: "record", Subject: rec.Name, Untrusted: rec.Untrusted})
	}
	total := chat + len(notes) + totalRecords
	notice := ""
	if query != "" && r.config != nil && r.record != nil {
		if writers, ok := reader.(*events.Writers); ok && writers != nil {
			archive, _ := args["archive"].(bool)
			past, err := pastChatSearch(ctx, writers, r.registry, r.config(), owner, s.ID, query, archive, max(0, offset-total), limit-len(entries))
			if err != nil {
				return "", err
			}
			entries = append(entries, past.entries...)
			total += past.total
			if !archive {
				notice = fmt.Sprintf("Archived chats excluded: %d.", past.archived)
			}
		}
	}
	encoded, err := json.Marshal(struct {
		Entries []recallEntry `json:"entries"`
		Total   int           `json:"total"`
	}{entries, total})
	if err == nil && notice != "" {
		suffix, _ := json.Marshal(notice)
		return string(encoded[:len(encoded)-1]) + ",\n\"archive_notice\":" + string(suffix) + "}", nil
	}
	return string(encoded), err
}

// chatTotal counts this chat's matching messages; a chat with no journal yet,
// or a caller with no journal at all, has none.
func chatTotal(reader ChatHistoryReader, sessionID, query string) (int, error) {
	if reader == nil {
		return 0, nil
	}
	result, err := reader.ReadChatHistory(sessionID, query, 0, 1)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	return result.Total, err
}

func allNotes(facts []memory.Fact) string {
	if len(facts) == 0 {
		return "No saved notes for this folder."
	}
	parts := []string{}
	for _, layer := range []string{"folder", "agent"} {
		notes := matchingNotes(layer, facts, "")
		if len(notes) == 0 {
			continue
		}
		heading := "Agent memory:"
		if layer == "folder" {
			heading = "Folder memory:"
		}
		lines := []string{heading}
		for _, note := range notes {
			label := note.Note
			if note.Subject != "" && note.Fact != "" {
				label = note.Subject + " / " + note.Fact + ": " + label
			}
			if note.Reference != "" {
				label += " (reference: " + note.Reference + ", store: " + note.Store + ")"
			}
			lines = append(lines, label)
		}
		parts = append(parts, strings.Join(lines, "\n"))
	}
	return strings.Join(parts, "\n\n")
}

func matchingNotes(layer string, facts []memory.Fact, query string) []recallEntry {
	needle := strings.ToLower(query)
	out := []recallEntry{}
	for index := len(facts) - 1; index >= 0; index-- {
		note := facts[index]
		if (note.Layer == "folder") == (layer == "folder") && strings.Contains(strings.ToLower(note.Line+" "+note.Subject+" "+note.Key), needle) {
			out = append(out, recallEntry{Source: "note", Layer: layer, Note: note.Line, Reference: note.Reference, Subject: note.Subject, Fact: note.Key, Scope: note.Scope, Store: note.Layer})
		}
	}
	return out
}

func historyInteger(args map[string]any, name string, fallback int) (int, error) {
	value, ok := args[name]
	if !ok {
		return fallback, nil
	}
	number, ok := value.(float64)
	if !ok || number != float64(int(number)) {
		return 0, fmt.Errorf("%s must be an integer", name)
	}
	return int(number), nil
}

func (r *Recall) CallDetailed(ctx context.Context, s *session.Session, args map[string]any) CallDetail {
	content, err := r.Call(ctx, s, args)
	var page struct{ Entries []struct{ Untrusted bool } }
	detail := CallDetail{Content: content, Err: err}
	if err == nil && json.Unmarshal([]byte(content), &page) == nil {
		for _, entry := range page.Entries {
			if entry.Untrusted {
				detail.Untrusted = true
				break
			}
		}
	}
	return detail
}
