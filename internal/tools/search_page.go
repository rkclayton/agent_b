package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"harness/internal/session"
)

type searchPageKey struct{}
type searchIdentityKey struct{}

func withSearchIdentity(ctx context.Context, identity string) context.Context {
	if ctx.Value(searchPageKey{}) == nil {
		return ctx
	}
	return context.WithValue(ctx, searchIdentityKey{}, identity)
}

type searchCursor struct {
	scope   [32]byte
	path    string
	line    int
	stamp   time.Time
	size    int64
	expires time.Time
}

type searchPage struct {
	resume   searchCursor
	request  [32]byte
	deadline time.Duration

	mu       sync.Mutex
	position searchCursor
	matches  []string
	finished string
	limit    string
	skipped  int
	limited  int
}

var errSearchPageLimit = errors.New("search result limit reached")

func invalidSearchCursor() error {
	return errors.New("search cursor is invalid or expired for this search; restart without cursor")
}

func searchRequestKey(item *session.Session, args map[string]any) [32]byte {
	data, _ := json.Marshal([]any{item.ID, item.AgentIDCopy(), item.Workspace, searchTarget(args), args["pattern"], args["path"], args["glob"], args["context_lines"]})
	return sha256.Sum256(data)
}

func pageForSearch(ctx context.Context, root string, settings any) (*searchPage, error) {
	page, _ := ctx.Value(searchPageKey{}).(*searchPage)
	if page == nil {
		return nil, nil
	}
	scope, _ := json.Marshal([]any{page.request, root, ctx.Value(searchIdentityKey{}), settings})
	position := searchCursor{scope: sha256.Sum256(scope)}
	if resume := page.resume; resume.path != "" {
		if resume.scope != position.scope {
			return nil, invalidSearchCursor()
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(resume.path)))
		if err != nil || (!resume.stamp.IsZero() && (!info.ModTime().Equal(resume.stamp) || info.Size() != resume.size)) {
			return nil, invalidSearchCursor()
		}
		position = resume
	}
	page.mu.Lock()
	page.position = position
	page.mu.Unlock()
	return page, nil
}

// WalkDir compares components in order and visits directories before descendants.
func searchSortKey(path string) string {
	return strings.ReplaceAll(path, "/", "\x00")
}

func (p *searchPage) skip(path string, entry fs.DirEntry) (bool, error) {
	if p == nil || p.resume.path == "" || path == "." {
		return false, nil
	}
	if path == p.resume.path {
		return p.resume.line == 0 && !entry.IsDir(), nil
	}
	if searchSortKey(path) >= searchSortKey(p.resume.path) {
		return false, nil
	}
	if entry.IsDir() {
		if strings.HasPrefix(p.resume.path, path+"/") {
			return false, nil
		}
		return true, filepath.SkipDir
	}
	return true, nil
}

func (p *searchPage) checkpoint(path string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.position.path, p.position.line, p.position.stamp, p.position.size = path, 0, time.Time{}, 0
}

func (p *searchPage) appendMatch(path string, line int, info fs.FileInfo, result string, limit int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.matches) == limit {
		p.limit = fmt.Sprintf("%d results", limit)
		return errSearchPageLimit
	}
	p.matches = append(p.matches, result)
	p.position.path, p.position.line = path, line
	if info != nil {
		p.position.stamp, p.position.size = info.ModTime(), info.Size()
	}
	return nil
}

func searchStopReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, errSearchPageLimit), errors.Is(err, errContentSearchLimit):
		return "limit reached"
	default:
		return "complete"
	}
}

func (p *searchPage) finish(err error, skipped int, limit string, limited int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.finished, p.skipped = searchStopReason(err), skipped
	p.limited = limited
	if p.limit == "" {
		p.limit = limit
	}
}

func (s *Search) searchPageResult(p *searchPage, status string) CallDetail {
	p.mu.Lock()
	defer p.mu.Unlock()
	count := len(p.matches)
	result := strings.Join(p.matches, "\n")
	partial := status != "complete" || p.skipped != 0 || p.limited != 0
	if count == 0 {
		result = "no matches"
		if partial {
			result = "no matches in scanned entries"
		}
	}
	heading := fmt.Sprintf("[search %s; %d results returned", status, count)
	if status == "timed out" {
		heading += fmt.Sprintf("; deadline %g seconds", p.deadline.Round(time.Millisecond).Seconds())
	}
	if status == "limit reached" && p.limit != "" {
		heading += "; limit " + p.limit
	}
	if p.skipped > 0 {
		heading += fmt.Sprintf("; %d inaccessible entries", p.skipped)
	}
	if p.limited > 0 {
		heading += fmt.Sprintf("; %d files capped at %d bytes; use read_file for the remainder", p.limited, contentSearchFileLimit)
	}
	var cursor string
	if status != "complete" {
		if p.position.path != "" {
			cursor = s.saveCursor(p.position)
			heading += "; resume with cursor=" + cursor
		} else {
			heading += "; narrow the path or pattern and retry"
		}
	}
	heading += "]"
	detail := CallDetail{Content: heading + "\n" + result, Metadata: map[string]any{"search_status": status, "search_heading": heading, "partial": partial, "truncated": status != "complete", "matches": count, "cursor": cursor}}
	if status == "timed out" && count == 0 {
		detail.Err = failuref(FailureTimeout, "%s", detail.Content)
	}
	return detail
}
