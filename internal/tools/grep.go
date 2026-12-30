package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/session"
)

const (
	contentSearchTimeout    = 30 * time.Second
	contentSearchFileLimit  = 8 << 20
	contentSearchByteLimit  = 64 << 20
	contentSearchEntryLimit = 20_000
)

var errContentSearchLimit = errors.New("content search limit reached")

func readSearchFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, contentSearchFileLimit+1))
}

type Grep struct {
	mu      sync.RWMutex
	cfg     config.GrepTool
	ignore  map[string]bool
	read    func(string) ([]byte, error)
	walkDir func(string, fs.WalkDirFunc) error
}

func NewGrep(cfg config.GrepTool, list config.ListDirTool) *Grep {
	ignore := make(map[string]bool, len(list.Ignore))
	for _, name := range list.Ignore {
		ignore[name] = true
	}
	return &Grep{cfg: cfg, ignore: ignore, read: readSearchFile, walkDir: filepath.WalkDir}
}
func (*Grep) Name() string { return "search_text" }
func (*Grep) Description() string {
	return "Search local file contents under path for pattern and return matching text lines, optionally filtering filenames with glob."
}
func (*Grep) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{"pattern": map[string]any{"type": "string"}, "path": map[string]any{"type": "string", "default": "."}, "glob": map[string]any{"type": "string"}}, "required": []string{"pattern"}}
}
func (g *Grep) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	cfg, ignore := g.config()
	cfg.MaxMatches = config.ContextToolLimit(cfg.MaxMatches, 50, toolWindow(s))
	pattern, ok := args["pattern"].(string)
	if !ok || pattern == "" {
		return "", fmt.Errorf("pattern is required")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", fmt.Errorf("invalid pattern: %v", err)
	}
	contextLines, err := searchContextLines(args)
	if err != nil {
		return "", err
	}
	path, _ := args["path"].(string)
	if path == "" {
		path = "."
	}
	captureIndex := s.IsCaptureIndex(path)
	glob, _ := args["glob"].(string)
	if glob != "" {
		if _, err := filepath.Match(glob, "probe"); err != nil {
			return "", fmt.Errorf("invalid glob: %v", err)
		}
	}
	readRoot, rootErr := s.ReadRoot(path)
	if rootErr != nil {
		return "", rootErr
	}
	root, err := resolveForSessionTool(ctx, s, readRoot, path)
	if err != nil {
		return "", err
	}
	if captureIndex {
		// The walk yields canonical paths. Use that same root for the virtual
		// names even when Windows opened the profile through a short path.
		readRoot, err = session.RealPath(readRoot)
		if err != nil {
			return "", err
		}
	}
	page, err := pageForSearch(ctx, root, []any{cfg, ignore})
	if err != nil {
		return "", err
	}
	search, cancel := context.WithTimeout(ctx, contentSearchTimeout)
	defer cancel()
	progress := outputObserver(ctx)
	if progress != nil {
		progress("Searching file contents")
	}
	matches := make([]string, 0, cfg.MaxMatches)
	total := 0
	skipped := 0
	covered, scanned, visited, limited, omitted := 0, 0, 0, 0, 0
	limitReason := ""
	err = g.walkDir(root, func(filePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if filePath != root && isInaccessible(walkErr) {
				skipped++
				return nil
			}
			return walkErr
		}
		if err := search.Err(); err != nil {
			return err
		}
		relative := filepath.ToSlash(workspaceRel(root, filePath))
		if skip, err := page.skip(relative, entry); skip {
			return err
		}
		visited++
		if visited > contentSearchEntryLimit {
			limitReason = fmt.Sprintf("%d entries", contentSearchEntryLimit)
			return errContentSearchLimit
		}
		if entry.IsDir() {
			if page != nil && relative != "." && !strings.HasPrefix(page.resume.path, relative+"/") {
				page.checkpoint(relative)
			}
			if filePath != root && ignore[entry.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || credential.IsStoragePath(filePath) {
			omitted++
			page.checkpoint(relative)
			return nil
		}
		if glob != "" {
			matched, _ := filepath.Match(glob, entry.Name())
			if !matched {
				page.checkpoint(relative)
				return nil
			}
		}
		data, readErr := g.read(filePath)
		if readErr != nil {
			if filePath != root && isInaccessible(readErr) {
				skipped++
				return nil
			}
			return readErr
		}
		if err := search.Err(); err != nil {
			return err
		}
		if page != nil && min(len(data), contentSearchFileLimit) > contentSearchByteLimit-scanned {
			limitReason = fmt.Sprintf("%d bytes per page", contentSearchByteLimit)
			return errContentSearchLimit
		}
		covered++
		limit := min(contentSearchFileLimit, contentSearchByteLimit-scanned)
		if len(data) > limit {
			limited++
			data = data[:limit]
			data = data[:bytes.LastIndexByte(data, '\n')+1]
			scanned += limit
		} else {
			scanned += len(data)
		}
		if progress != nil && covered%16 == 0 {
			progress(fmt.Sprintf("Searched %d files", covered))
		}
		sample := data
		if len(sample) > 8192 {
			sample = sample[:8192]
		}
		if strings.IndexByte(string(sample), 0) >= 0 {
			page.checkpoint(relative)
			return nil
		}
		rel := filepath.ToSlash(workspaceRel(readRoot, filePath))
		if captureIndex {
			rel = "capture:/" + rel
			if path == "capture:/corrections" || strings.HasPrefix(path, "capture:/corrections/") {
				rel = "capture:/corrections/" + filepath.Base(filePath)
			}
		}
		index, position := 0, 0
		text := normalizeLF(string(data))
		var info fs.FileInfo
		for line := range strings.SplitSeq(text, "\n") {
			index++
			start := position
			position += len(line) + 1
			if index%256 == 0 && search.Err() != nil {
				return search.Err()
			}
			if !re.MatchString(line) {
				continue
			}
			if page != nil && relative == page.resume.path && index <= page.resume.line {
				continue
			}
			total++
			if page == nil && len(matches) >= cfg.MaxMatches {
				continue
			}
			result := renderSearchMatch(rel, text, start, index, line, contextLines, cfg.MaxLineChars)
			if page == nil {
				matches = append(matches, result)
				continue
			}
			if info == nil {
				info, _ = entry.Info()
			}
			if err := page.appendMatch(relative, index, info, result, cfg.MaxMatches); err != nil {
				return err
			}
		}
		page.checkpoint(relative)
		return nil
	})
	if page != nil && (err == nil || errors.Is(err, errSearchPageLimit) || errors.Is(err, errContentSearchLimit) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
		page.finish(err, skipped, limitReason, limited)
		return "", nil
	}
	bounded := errors.Is(err, errContentSearchLimit) || (errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil)
	if err != nil && !bounded {
		return "", err
	}
	result := "no matches"
	if total > 0 {
		result = strings.Join(matches, "\n")
	}
	if bounded || limited > 0 {
		remaining := ""
		if bounded {
			remaining = "; remaining entries were not scanned"
		}
		result += fmt.Sprintf("\n[covered %d files and %d bytes; skipped %d files and limited %d files%s]", covered, scanned, skipped+omitted, limited, remaining)
	}
	if total > len(matches) {
		result += fmt.Sprintf("\n[%d of %d matches shown]", len(matches), total)
	}
	return withSkippedInaccessible(result, skipped), nil
}

func searchContextLines(args map[string]any) (int, error) {
	count := number(args["context_lines"], 0)
	if count < 0 || count > 10 {
		return 0, failuref(FailureInvalidArgs, "context_lines must be from 0 to 10")
	}
	return count, nil
}

func renderSearchMatch(path, text string, start, number int, line string, radius, limit int) string {
	match := fmt.Sprintf("%s:%d: %s", path, number, clipSearchLine(line, limit))
	if radius == 0 {
		return match
	}
	before, after := make([]string, 0, radius), make([]string, 0, radius)
	for distance, end := 1, start-1; distance <= radius && end >= 0; distance++ {
		beg := strings.LastIndexByte(text[:end], '\n') + 1
		before = append(before, fmt.Sprintf("%s:%d- %s", path, number-distance, clipSearchLine(text[beg:end], limit)))
		end = beg - 1
	}
	for distance, next := 1, start+len(line)+1; distance <= radius && next < len(text); distance++ {
		value, _, _ := strings.Cut(text[next:], "\n")
		after = append(after, fmt.Sprintf("%s:%d- %s", path, number+distance, clipSearchLine(value, limit)))
		next += len(value) + 1
	}
	slices.Reverse(before)
	return strings.Join(append(append(before, match), after...), "\n")
}

func clipSearchLine(value string, limit int) string {
	count := 0
	for index := range value {
		if count == limit {
			return value[:index] + "…"
		}
		count++
	}
	return value
}
func (g *Grep) Configure(value config.Config) {
	g.mu.Lock()
	g.cfg = value.Tools.Grep
	g.ignore = make(map[string]bool, len(value.Tools.ListDir.Ignore))
	for _, name := range value.Tools.ListDir.Ignore {
		g.ignore[name] = true
	}
	g.mu.Unlock()
}
func (g *Grep) config() (config.GrepTool, map[string]bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	ignore := make(map[string]bool, len(g.ignore))
	for name, value := range g.ignore {
		ignore[name] = value
	}
	return g.cfg, ignore
}
