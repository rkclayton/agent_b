package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/session"
)

type ListDir struct {
	mu      sync.RWMutex
	cfg     config.ListDirTool
	ignored map[string]bool
	readDir func(string) ([]os.DirEntry, error)
	lookup  RepositoryLookup
}

type RepositoryLookup func(context.Context, *session.Session, string) (session.RepositoryLookup, error)

func NewListDir(cfg config.ListDirTool, lookup ...RepositoryLookup) *ListDir {
	t := &ListDir{cfg: cfg, ignored: map[string]bool{"build": true}, readDir: os.ReadDir}
	if len(lookup) > 0 {
		t.lookup = lookup[0]
	}
	for _, name := range cfg.Ignore {
		t.ignored[name] = true
	}
	return t
}
func (*ListDir) Name() string { return "list_dir" }
func (t *ListDir) Description() string {
	if t.lookup != nil {
		return "List a directory and its subfolders by depth on this PC or an SSH host. Use repository alone to look up a local checkout."
	}
	return "List the entries in a directory on this PC or an SSH host, with an optional depth."
}
func (t *ListDir) Schema() map[string]any {
	arguments := map[string]any{
		"path":  map[string]any{"description": "Folder to list; defaults to the current folder.", "type": "string", "default": "."},
		"host":  sshHostSchema(),
		"depth": map[string]any{"description": "Directory levels to list, from one (default) through three.", "type": "integer", "default": 1, "maximum": 3},
	}
	if t.lookup != nil {
		arguments["repository"] = map[string]any{"type": "string", "maxLength": 128, "description": "A checkout name. If lookup is ambiguous, ask which candidate to use. Lookup does not grant folder access."}
	}
	return map[string]any{"type": "object", "properties": arguments}
}
func (t *ListDir) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	if value, present := args["repository"]; present {
		if t.lookup == nil {
			return "", failuref(FailureNotFound, "checkout lookup is unavailable")
		}
		name, ok := value.(string)
		if !ok || len(args) != 1 {
			return "", failuref(FailureInvalidArgs, "pass the checkout name in repository by itself")
		}
		answer, err := t.lookup(ctx, s, name)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(answer)
		return string(raw), err
	}
	cfg, ignored := t.config()
	cfg.MaxEntries = config.ContextToolLimit(cfg.MaxEntries, 300, toolWindow(s))
	path, _ := args["path"].(string)
	if path == "" {
		path = "."
	}
	depth := number(args["depth"], 1)
	if depth < 1 || depth > 3 {
		return "", fmt.Errorf("depth must be between 1 and 3")
	}
	if _, remote := args["host"]; remote {
		return listSSHDir(ctx, args, depth, cfg.MaxEntries, ignored)
	}
	readRoot, rootErr := s.ReadRoot(path)
	if rootErr != nil {
		return "", rootErr
	}
	root, err := resolveForSessionTool(ctx, s, readRoot, path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory: %s", path)
	}
	all := []string{}
	skipped := 0
	var walk func(string, int) error
	walk = func(dir string, level int) error {
		entries, err := t.readDir(dir)
		if err != nil {
			if dir != root && isInaccessible(err) {
				skipped++
				return nil
			}
			return err
		}
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].IsDir() != entries[j].IsDir() {
				return entries[i].IsDir()
			}
			return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
		})
		for _, entry := range entries {
			if credential.IsStoragePath(entry.Name()) || (entry.IsDir() && ignored[entry.Name()]) {
				continue
			}
			prefix := strings.Repeat("  ", level-1)
			name := entry.Name()
			if entry.IsDir() {
				name += "/"
			}
			all = append(all, prefix+name)
			if entry.IsDir() && level < depth {
				if err := walk(filepath.Join(dir, entry.Name()), level+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(root, 1); err != nil {
		return "", err
	}
	if len(all) > cfg.MaxEntries {
		left := len(all) - cfg.MaxEntries
		all = append(all[:cfg.MaxEntries], fmt.Sprintf("[… %d more entries]", left))
	}
	s.Touch(path)
	if len(all) == 0 {
		return withSkippedInaccessible("directory is empty", skipped), nil
	}
	return withSkippedInaccessible(strings.Join(all, "\n"), skipped), nil
}
func (t *ListDir) Configure(value config.Config) {
	t.mu.Lock()
	t.cfg = value.Tools.ListDir
	t.ignored = map[string]bool{"build": true}
	for _, name := range t.cfg.Ignore {
		t.ignored[name] = true
	}
	t.mu.Unlock()
}
func (t *ListDir) config() (config.ListDirTool, map[string]bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	ignored := make(map[string]bool, len(t.ignored))
	for name, value := range t.ignored {
		ignored[name] = value
	}
	return t.cfg, ignored
}
