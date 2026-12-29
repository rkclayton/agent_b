package tools

import (
	"context"
	"errors"
	"io/fs"
	"sort"
	"time"

	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

type pastSearchPage struct {
	entries         []recallEntry
	total, archived int
	catalog         []chatCatalogLine
	more            int
}
type chatCatalogLine struct{ Title, Date string }

func pastChatSearch(ctx context.Context, w *events.Writers, registry *session.Registry, cfg config.Config, agent, current, query string, archive bool, offset, limit int) (pastSearchPage, error) {
	return visitPastChats(ctx, w, registry, cfg, agent, current, query, archive, offset, limit, nil)
}
func visitPastChats(ctx context.Context, w *events.Writers, registry *session.Registry, cfg config.Config, agent, current, query string, archive bool, offset, limit int, visit func(recallEntry)) (pastSearchPage, error) {
	var page pastSearchPage
	var first error
	entries, err := chatstore.New(w.ChatDir()).Scan()
	if err != nil {
		return page, err
	}
	if registry != nil {
		managed := make(map[string]bool, len(entries))
		for _, e := range entries {
			managed[e.Metadata.ID] = true
		}
		for _, e := range registry.ProjectChats(w) {
			if !managed[e.Metadata.ID] {
				entries = append(entries, e)
			}
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i].Metadata, entries[j].Metadata
		if a.Created.Equal(b.Created) {
			return a.ID < b.ID
		}
		return a.Created.After(b.Created)
	})
	allowed := visibleChatAgent(cfg, agent)
	for _, entry := range entries {
		meta := entry.Metadata
		if meta.ID == current {
			continue
		}
		needle := query
		if !archive && !meta.ArchivedAt.IsZero() {
			needle = ""
		}
		quote, eligible, err := w.PastChatMatch(ctx, meta.ID, needle, "", allowed)
		if err != nil {
			if ctx.Err() != nil {
				return page, ctx.Err()
			}
			if first == nil {
				first = err
			}
			continue
		}
		if !eligible {
			continue
		}
		var latest chatstore.Metadata
		if entry.Path == "" {
			var found bool
			latest, found = registry.ProjectChat(w, meta.ID)
			if !found {
				continue
			}
		} else {
			latest, err = chatstore.ReadMetadata(entry.Path)
		}
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		if latest.ID != meta.ID || !latest.Created.Equal(meta.Created) {
			continue
		}
		date := latest.Created.Format(time.DateOnly)
		if latest.ArchivedAt.IsZero() {
			if len(page.catalog) < 32 {
				page.catalog = append(page.catalog, chatCatalogLine{latest.Label, date})
			} else {
				page.more++
			}
		} else {
			page.archived++
			if !archive {
				continue
			}
		}
		if quote.Text == "" {
			continue
		}
		e := recallEntry{Source: "past_chat", Author: messageAuthor(quote.Role), ChatID: meta.ID, Created: meta.Created.Format(time.RFC3339Nano), Title: latest.Label, Date: date, Untrusted: true, Historical: &quote}
		if visit != nil {
			visit(e)
		} else if page.total >= offset && len(page.entries) < limit {
			page.entries = append(page.entries, e)
		}
		page.total++
	}
	return page, first
}

func visibleChatAgent(cfg config.Config, agent string) func(string) bool {
	visible := make(map[string]bool, len(cfg.Agents))
	callerKnown := false
	for _, owner := range cfg.Agents {
		if config.ValidAgentOwnerID(owner.OwnerID) {
			callerKnown = callerKnown || owner.OwnerID == agent
			visible[owner.OwnerID] = !owner.Private || owner.OwnerID == agent
		}
	}
	return func(id string) bool { return callerKnown && visible[id] }
}
