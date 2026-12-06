package tools

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"harness/internal/config"
	"harness/internal/session"
)

const (
	codeScanEntries  = 1000
	codeOutlineFiles = 24
)

var codeMarkers = map[string][]string{
	"go":         {"go.work", "go.mod"},
	"python":     {"pyrightconfig.json", "pyproject.toml", "setup.py"},
	"typescript": {"tsconfig.json", "jsconfig.json", "package.json"},
	"rust":       {"Cargo.toml"},
	"csharp":     {"global.json"},
}

var codeExtensions = map[string][]string{
	"go": {".go"}, "python": {".py"}, "typescript": {".ts", ".tsx", ".js", ".jsx"},
	"rust": {".rs"}, "csharp": {".cs"},
}

func codeLanguage(extension string) string {
	switch strings.ToLower(extension) {
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts":
		return "typescript"
	case ".py", ".pyi":
		return "python"
	case ".go":
		return "go"
	case ".rs":
		return "rust"
	case ".cs":
		return "csharp"
	default:
		return strings.ToLower(extension)
	}
}

func codeTrustedRoot(target string, folders []config.TrustedFolder) string {
	real, err := session.RealPath(target)
	if err != nil {
		return ""
	}
	best := ""
	for _, folder := range folders {
		if root, err := session.RealPath(folder.Path); err == nil && within(root, real) && len(root) > len(best) {
			best = root
		}
	}
	return best
}

func withLSPIdentity(ctx context.Context, mode, root string) context.Context {
	return context.WithValue(ctx, lspIdentityKey{}, lspIdentity{mode: mode, root: root})
}

func (c *Code) project(ctx context.Context, s *session.Session, requested string) (root, file string, err error) {
	workspace, _ := s.WorkspaceLocation()
	workspace, err = session.RealPath(workspace)
	if err != nil {
		return "", "", err
	}
	if requested == "" {
		return workspace, workspace, nil
	}
	file, err = session.RealPath(outsideTarget(s, "code", map[string]any{"path": requested}))
	if err != nil {
		return "", "", err
	}
	if protectedCredentialPath(file) {
		return "", "", fmt.Errorf("credential store rule: file tools cannot access stored credential files")
	}
	authorized := workspace
	if !within(workspace, file) {
		identity, _ := ctx.Value(lspIdentityKey{}).(lspIdentity)
		authorized = identity.root
		if authorized == "" || !within(authorized, file) {
			return "", "", fmt.Errorf("path is outside the folder")
		}
	}
	directory := holdingFolder(file)
	root = directory
	if within(workspace, file) {
		root = workspace
	}
	language := codeLanguage(filepath.Ext(file))
	for current, depth := directory, 0; depth < 24 && within(authorized, current); current, depth = filepath.Dir(current), depth+1 {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		// A full drive grant lets a tool reach a named project on the drive.
		// It never makes the drive itself the language-server project.
		if filepath.Dir(current) == current {
			break
		}
		if hasCodeMarker(current, codeMarkers[language]) {
			root = current
			break
		}
	}
	if filepath.Dir(root) == root || protectedCredentialPath(root) {
		return "", "", fmt.Errorf("choose a project folder or source file")
	}
	return root, file, nil
}

func hasCodeMarker(root string, markers []string) bool {
	for _, name := range markers {
		if info, err := os.Stat(filepath.Join(root, name)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func (c *Code) sourceFiles(ctx context.Context, root string, limit int) ([]string, bool) {
	if ctx.Err() != nil {
		return nil, true
	}
	root, err := session.RealPath(root)
	if err != nil {
		return nil, false
	}
	var result []string
	pending := []string{root}
	remaining := codeScanEntries
	ignored := codeIgnorePatterns(root, c.diagnostics.ignorePatterns())
	for len(pending) > 0 && remaining > 0 && len(result) < limit {
		if ctx.Err() != nil {
			return result, true
		}
		dir := pending[0]
		pending = pending[1:]
		file, err := os.Open(dir)
		if err != nil {
			continue
		}
		entries, err := file.ReadDir(remaining)
		file.Close()
		if err != nil && err != io.EOF {
			continue
		}
		remaining -= len(entries)
		slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
		for _, entry := range entries {
			if ctx.Err() != nil {
				return result, true
			}
			child := filepath.Join(dir, entry.Name())
			relative, _ := filepath.Rel(root, child)
			if entry.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 || codeIgnored(ignored, filepath.ToSlash(relative), entry.Name()) {
				continue
			}
			if entry.IsDir() {
				pending = append(pending, child)
				continue
			}
			if entry.Type().IsRegular() && len(c.diagnostics.configured(filepath.Ext(child))) > 0 {
				real, err := session.RealPath(child)
				if err == nil && within(root, real) && !protectedCredentialPath(real) {
					result = append(result, real)
				}
			}
			if len(result) >= limit {
				return result, true
			}
		}
	}
	return result, remaining == 0 || len(pending) > 0
}

func codeIgnorePatterns(root string, configured []string) []string {
	patterns := append([]string{".git", "node_modules", "vendor", "dist", "build", "bin", "obj", "__pycache__", ".venv", "target", ".agentb-language-check-*"}, configured...)
	current, err := os.OpenRoot(root)
	if err != nil {
		return patterns
	}
	defer current.Close()
	file, err := current.Open(".gitignore")
	if err != nil {
		return patterns
	}
	defer file.Close()
	data, _ := io.ReadAll(io.LimitReader(file, 8192))
	for _, entry := range strings.Split(string(data), "\n") {
		entry = strings.TrimSpace(entry)
		if entry != "" && !strings.HasPrefix(entry, "#") && !strings.HasPrefix(entry, "!") {
			patterns = append(patterns, strings.Trim(entry, "/"))
		}
		if len(patterns) >= 100 {
			break
		}
	}
	return patterns
}

func codeIgnored(patterns []string, relative, name string) bool {
	for _, pattern := range patterns {
		if yes, _ := path.Match(pattern, name); yes {
			return true
		}
		if yes, _ := path.Match(pattern, relative); yes || relative == pattern || strings.HasPrefix(relative, pattern+"/") {
			return true
		}
	}
	return false
}
