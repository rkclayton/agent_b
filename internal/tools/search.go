package tools

import (
	"context"
	"crypto/rand"
	"fmt"
	"sync"
	"time"

	"harness/internal/config"
	"harness/internal/session"
)

// one search tool with a target, replacing search_text and
// find_files.
//
// The two had overlapping descriptions - each had to say "unlike the other
// one" - and the model sometimes picked the wrong one. They also cost 190
// tokens of schema on every request for what is one question asked of two
// different things: the contents of files, or their names.
//
// Nothing about either search changes. This dispatches on `target` and the two
// implementations behind it are the ones that were already there, jail, byte
// windows, result shapes and all.
type Search struct {
	content Tool
	names   Tool
	walks   chan struct{}
	timeout time.Duration
	mu      sync.Mutex
	cursors map[string]searchCursor
}

// The two it dispatches to are taken as they are already built and wrapped, so
// the file-identity wrapper and everything else around them still applies.
func NewSearch(content, names Tool) *Search {
	return &Search{content: content, names: names, walks: make(chan struct{}, 16), timeout: contentSearchTimeout, cursors: make(map[string]searchCursor)}
}

func (*Search) Name() string { return "search" }

// Under 60 tokens, and it no longer has to distinguish itself from a sibling.
func (*Search) Description() string {
	return "Find text in one file or a folder on this PC or an SSH host, with optional lines around each match. Use search instead of shell grep or Select-String. target=name finds filenames. Search stops after 30 seconds."
}

func (*Search) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"pattern":       map[string]any{"description": "Content pattern or filename glob, according to target.", "type": "string"},
		"path":          map[string]any{"description": "File or folder to search; defaults to the current folder. Use capture:/ to find inbox captures.", "type": "string", "default": "."},
		"target":        map[string]any{"description": "Search file content (default) or match file names.", "type": "string", "enum": []string{"content", "name"}, "default": "content"},
		"glob":          map[string]any{"type": "string", "description": "with target=content only: limit to filenames matching this glob"},
		"cursor":        map[string]any{"type": "string", "description": "resume a partial search with the same arguments"},
		"host":          sshHostSchema(),
		"context_lines": map[string]any{"type": "integer", "minimum": 0, "maximum": 10, "description": "Lines before and after each text match."},
	}, "required": []string{"pattern"}}
}

// searchTarget reads the target, defaulting to content - the question asked far
// more often, and the one the pair's default behaviour already favoured.
func searchTarget(args map[string]any) string {
	if value, _ := args["target"].(string); value == "name" {
		return "name"
	}
	return "content"
}

func (s *Search) Call(ctx context.Context, item *session.Session, args map[string]any) (string, error) {
	detail := s.CallDetailed(ctx, item, args)
	return detail.Content, detail.Err
}

// CallDetailed passes through when the tool behind the target has one, so a
// narrowly scoped operator retry is still offered exactly as it was.
func (s *Search) CallDetailed(ctx context.Context, item *session.Session, args map[string]any) CallDetail {
	if _, remote := args["host"]; remote {
		limits := config.GrepTool{MaxMatches: 50, MaxLineChars: 200}
		content := s.content
		if identity, ok := content.(*identityFileTool); ok {
			content = identity.tool
		}
		if grep, ok := content.(*Grep); ok {
			limits, _ = grep.config()
		}
		limit := config.ContextToolLimit(limits.MaxMatches, 50, toolWindow(item))
		if searchTarget(args) == "name" {
			limit = globMaxResults
		}
		return s.run(ctx, item, args, func(ctx context.Context) CallDetail {
			return searchSSHFiles(ctx, args, limit, limits.MaxLineChars)
		})
	}
	result := s.run(ctx, item, args, func(ctx context.Context) CallDetail {
		tool := s.pick(args)
		if detailed, ok := tool.(DetailedTool); ok {
			return detailed.CallDetailed(ctx, item, args)
		}
		content, err := tool.Call(ctx, item, args)
		return CallDetail{Content: content, Err: err}
	})
	path, _ := args["path"].(string)
	return captureReadDetail(item, path, result)
}

func (s *Search) CallAsOperator(ctx context.Context, item *session.Session, args map[string]any) (string, error) {
	tool := s.pick(args)
	override, ok := tool.(OperatorOverrideTool)
	if !ok {
		return "", fmt.Errorf("search target has no user-identity override")
	}
	detail := s.run(ctx, item, args, func(ctx context.Context) CallDetail {
		content, err := override.CallAsOperator(ctx, item, args)
		return CallDetail{Content: content, Err: err}
	})
	return detail.Content, detail.Err
}

// The walk stops cooperatively. Keep a second deadline around the OS calls,
// and limit the number of walks that can still be waiting for an OS response.
func (s *Search) run(parent context.Context, item *session.Session, args map[string]any, walk func(context.Context) CallDetail) CallDetail {
	cursor, _ := args["cursor"].(string)
	var resume searchCursor
	if cursor != "" {
		s.mu.Lock()
		resume = s.cursors[cursor]
		s.mu.Unlock()
		if !resume.expires.After(time.Now()) {
			return CallDetail{Err: invalidSearchCursor()}
		}
	}
	page := &searchPage{resume: resume, request: searchRequestKey(item, args), deadline: s.timeout}
	if deadline, ok := parent.Deadline(); ok {
		page.deadline = min(page.deadline, max(0, time.Until(deadline)))
	}
	select {
	case s.walks <- struct{}{}:
	default:
		return CallDetail{Err: fmt.Errorf("search unavailable: previous filesystem requests are still pending")}
	}
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	observed := context.WithValue(ctx, searchPageKey{}, page)
	done := make(chan CallDetail, 1)
	go func() {
		defer func() { <-s.walks }()
		done <- walk(observed)
	}()
	select {
	case detail := <-done:
		if detail.OperatorOverrideReason == "" && ctx.Err() != nil {
			partial := s.searchPageResult(page, searchStopReason(ctx.Err()))
			partial.OperatorContext = detail.OperatorContext
			return partial
		}
		if page.finished != "" && detail.Err == nil {
			result := s.searchPageResult(page, page.finished)
			result.OperatorContext = detail.OperatorContext
			return result
		}
		return detail
	case <-ctx.Done():
		return s.searchPageResult(page, searchStopReason(ctx.Err()))
	}
}

func (s *Search) saveCursor(cursor searchCursor) string {
	token := rand.Text()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cursors) >= 128 {
		var oldest string
		for key, value := range s.cursors {
			if oldest == "" || value.expires.Before(s.cursors[oldest].expires) {
				oldest = key
			}
		}
		delete(s.cursors, oldest)
	}
	cursor.expires = time.Now().Add(15 * time.Minute)
	s.cursors[token] = cursor
	return token
}

func (s *Search) pick(args map[string]any) Tool {
	if searchTarget(args) == "name" {
		return s.names
	}
	return s.content
}

// searchAliases are the two names this tool replaced. They are accepted for one
// release so a model that learned them, or a saved plan that names them, is not
// broken by the merge; the result gives the current invocation. The registry
// itself counts twelve after web_search - an alias is not a tool.
var searchAliases = map[string]string{
	"search_text": "content",
	"find_files":  "name",
}

const searchAliasNotice = "note: use `search` with target=%s.\n"
