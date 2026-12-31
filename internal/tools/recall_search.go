package tools

import (
	"container/heap"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/recallquery"
	"harness/internal/session"
)

// Keep only the requested prefix. The heap root is the least relevant entry.
type recallHit struct {
	entry        recallEntry
	score, order int
	at           time.Time
}
type recallHeap []recallHit

func (h recallHeap) Len() int { return len(h) }
func (h recallHeap) Less(i, j int) bool {
	a, b := h[i], h[j]
	if a.score != b.score {
		return a.score < b.score
	}
	if !a.at.Equal(b.at) {
		return a.at.Before(b.at)
	}
	return a.order < b.order
}
func (h recallHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *recallHeap) Push(x any)   { *h = append(*h, x.(recallHit)) }
func (h *recallHeap) Pop() any     { end := len(*h) - 1; v := (*h)[end]; *h = (*h)[:end]; return v }

type recallPage struct {
	Entries     []recallEntry `json:"entries"`
	Total       int           `json:"total"`
	Found       *[]string     `json:"found,omitempty"`
	Missing     *[]string     `json:"missing,omitempty"`
	Unavailable []string      `json:"unavailable,omitempty"`
	Notice      string        `json:"archive_notice,omitempty"`
}

func (r *Recall) search(ctx context.Context, s *session.Session, owner, query string, archive bool, offset, limit int, facts []memory.Fact, factsErr error) (string, error) {
	q := recallquery.New(query)
	page := recallPage{Entries: []recallEntry{}}
	var hits recallHeap
	seen := make([]bool, len(q.Words))
	all := false
	add := func(e recallEntry, m recallquery.Match, at time.Time) {
		if m.Score == 0 {
			return
		}
		page.Total++
		if m.Score >= len(q.Words) {
			all = true
		}
		for i, found := range m.Found {
			seen[i] = seen[i] || found
		}
		e.Lines = m.Lines
		hit := recallHit{e, m.Score, page.Total, at}
		if len(hits)-offset < limit {
			heap.Push(&hits, hit)
		} else if (recallHeap{hits[0], hit}).Less(0, 1) {
			hits[0] = hit
			heap.Fix(&hits, 0)
		}
	}
	if factsErr != nil {
		page.Unavailable = append(page.Unavailable, "notes")
	}
	for _, n := range facts {
		at, _ := time.Parse(time.DateOnly, n.Date)
		m := q.Match(n.Line + " " + n.Subject + " " + n.Key)
		layer := "agent"
		if n.Layer == "folder" {
			layer = "folder"
		}
		add(recallEntry{Source: "note", Layer: layer, Note: n.Line, Reference: n.Reference, Subject: n.Subject, Fact: n.Key, Scope: n.Scope, Store: n.Layer, Untrusted: n.UntrustedInTurn}, m, at)
	}
	if err := r.memory.VisitRecords(owner, s.MemoryFolder(), q, func(rec memory.RecordInfo, m recallquery.Match) {
		add(recallEntry{Source: "record", Subject: rec.Name, Untrusted: rec.Untrusted}, m, rec.Modified)
	}); err != nil {
		page.Unavailable = append(page.Unavailable, "records")
	}
	var reader ChatHistoryReader
	if r.record != nil {
		reader = r.record()
	}
	title, _ := s.AutomaticName()
	date := ""
	if !s.CreatedAt.IsZero() {
		date = s.CreatedAt.Format(time.DateOnly)
	}
	read := func(message events.Message, at time.Time) {
		// A nested historical citation must still be eligible before its text
		// can be used as search evidence.
		match := q.Match(message.Content)
		if (match.Score > 0 || message.ID == query) && message.Name == "recall" && strings.Contains(message.Content, "historical_evidence") {
			message.Content = r.RetainedContent(ctx, s, message)
			match = q.Match(message.Content)
		}
		if match.Score == 0 && message.ID == query {
			match = q.Match(message.ID)
		}
		if match.Score == 0 {
			return
		}
		entry := recallEntry{Source: "chat", Author: messageAuthor(message.Role), Title: title, Date: date, Message: &message}
		if len(message.Content) > 4096 || message.Tokens > 1024 {
			if lines := q.Evidence(message.Content); len(lines) > 0 {
				match.Lines = lines
			}
			if message.Role == "tool" {
				entry.Reference = message.Name + ":" + message.ID
				entry.Untrusted = !message.UserAttachmentRead
			}
			message.Content = ""
			message.Reasoning = ""
			message.ToolCalls = nil
			message.Attachments = nil
		}
		add(entry, match, at)
	}
	if w, ok := reader.(*events.Writers); ok && w != nil {
		if err := w.VisitChatMessages(ctx, s.ID, read); err != nil {
			page.Unavailable = append(page.Unavailable, "chat")
		}
		if r.config != nil {
			past, err := visitPastChats(ctx, w, r.registry, r.config(), owner, s.ID, query, archive, 0, 0, func(entry recallEntry) {
				at, err := time.Parse(time.RFC3339Nano, entry.Historical.Timestamp)
				if err != nil {
					at, _ = time.Parse(time.RFC3339Nano, entry.Created)
				}
				add(entry, entry.Historical.Match, at)
			})
			if err != nil {
				page.Unavailable = append(page.Unavailable, "earlier chats")
			}
			if !archive {
				page.Notice = fmt.Sprintf("Archived chats excluded: %d.", past.archived)
			}
		}
	} else if reader != nil && !ok {
		for start := 0; ; {
			rows, err := reader.ReadChatHistory(s.ID, "", start, 50)
			if err != nil {
				page.Unavailable = append(page.Unavailable, "chat")
				break
			}
			for _, m := range rows.Entries {
				read(m, time.Time{})
			}
			start += len(rows.Entries)
			if len(rows.Entries) == 0 || start >= rows.Total {
				break
			}
		}
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	sort.Sort(sort.Reverse(hits))
	for _, h := range hits[min(len(hits), offset):] {
		page.Entries = append(page.Entries, h.entry)
	}
	if !all {
		found, missing := []string{}, []string{}
		page.Found, page.Missing = &found, &missing
		for i, word := range q.Words {
			if seen[i] {
				found = append(found, word)
			} else {
				missing = append(missing, word)
			}
		}
	}
	data, err := json.Marshal(page)
	return string(data), err
}
