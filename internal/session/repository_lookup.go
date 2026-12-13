package session

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

const lookupCandidateLimit = 12

type RepositoryCandidate struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Source   string `json:"source"`
	Verified bool   `json:"verified"`
}

type RepositoryLookup struct {
	Status     string                `json:"status"`
	Candidates []RepositoryCandidate `json:"candidates"`
	Message    string                `json:"message"`
}

// LookupRepository consults the current profile's published folder metadata on
// request. It never enrolls a folder or changes a session's selected workspace.
func (r *Registry) LookupRepository(ctx context.Context, item *Session, name string) (RepositoryLookup, error) {
	name = strings.TrimSpace(name)
	if len(name) == 0 || len(name) > 128 || strings.ContainsAny(name, "/\\:\x00\r\n") || repositoryKey(name) == "" {
		return RepositoryLookup{}, fmt.Errorf("provide a checkout name, such as the folder name")
	}
	entries, indexErr := r.Repositories()
	workspace, _ := item.WorkspaceLocation()
	result := lookupRepository(ctx, workspace, r.dataRoot, name, entries, localCheckoutVolume, verifyCheckout)
	if indexErr != nil {
		result.Message += " The current profile's folder index could not be read."
	}
	return result, ctx.Err()
}

func lookupRepository(ctx context.Context, workspace, dataRoot, name string, entries []Repository, local func(string) bool, verify func(string) bool) RepositoryLookup {
	type scored struct {
		candidate RepositoryCandidate
		score     int
	}
	family, platform := repositoryFamily(name)
	key := repositoryKey(name)
	matches := make(map[string]scored, lookupCandidateLimit)
	overLimit := false
	add := func(path, source string, aliases []string, selected bool, priority int) {
		if ctx.Err() != nil || path == "" || !filepath.IsAbs(path) || metadataPathInside(path, dataRoot) {
			return
		}
		base := filepath.Base(path)
		baseFamily, basePlatform := repositoryFamily(base)
		score := 0
		switch {
		case repositoryKey(base) == key:
			score = 2
		case family != "" && baseFamily == family && (platform == "" || platform == basePlatform || platform == "windows" && basePlatform == ""):
			score = 1
		}
		for _, alias := range aliases {
			if repositoryKey(alias) == key {
				score = 2
				break
			}
		}
		if score != priority {
			return
		}
		pathKey := strings.ToLower(filepath.Clean(path))
		if earlier, ok := matches[pathKey]; ok && earlier.score >= score {
			return
		}
		if len(matches) == lookupCandidateLimit {
			overLimit = true
			return
		}
		verified := false
		if local(path) {
			if !verify(path) {
				return
			}
			verified = true
		} else if !selected || score != 2 {
			return
		}
		matches[pathKey] = scored{candidate: RepositoryCandidate{Name: base, Path: path, Source: source, Verified: verified}, score: score}
	}
	for _, priority := range []int{2, 1} {
		if workspace != "" && !metadataPathInside(workspace, dataRoot) {
			if !local(workspace) {
				add(workspace, "selected network workspace", nil, true, priority)
			} else {
				for path, depth := workspace, 0; depth < 12 && !metadataPathInside(path, dataRoot); depth++ {
					add(path, "selected workspace", nil, false, priority)
					parent := filepath.Dir(path)
					if parent == path {
						break
					}
					path = parent
				}
			}
		}
		for _, entry := range entries {
			add(entry.Path, "registered folder", entry.Aliases, false, priority)
		}
		if len(matches) > 0 {
			break
		}
	}
	result := RepositoryLookup{Status: "none", Candidates: []RepositoryCandidate{}, Message: "No matching local checkout was verified."}
	if ctx.Err() != nil {
		return result
	}
	for _, found := range matches {
		result.Candidates = append(result.Candidates, found.candidate)
	}
	sortRepositoryCandidates(result.Candidates)
	switch {
	case len(result.Candidates) > 1 || overLimit:
		result.Status, result.Message = "ambiguous", "Which checkout did you mean?"
	case len(result.Candidates) == 1 && result.Candidates[0].Verified:
		result.Status, result.Message = "found", "Matching local checkout. Its access and the chat's selected folder are separate."
	case len(result.Candidates) == 1:
		result.Status, result.Message = "selected_network", "The chat already uses this network folder. An explicit listing can check it."
	}
	return result
}

func sortRepositoryCandidates(values []RepositoryCandidate) {
	slices.SortFunc(values, func(a, b RepositoryCandidate) int {
		return strings.Compare(strings.ToLower(a.Path), strings.ToLower(b.Path))
	})
}

func repositoryKey(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
}

func repositoryFamily(name string) (family, platform string) {
	parts := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(parts) > 1 {
		switch parts[len(parts)-1] {
		case "windows", "win", "desktop":
			platform = "windows"
		case "mac", "macos":
			platform = "mac"
		case "server", "vps":
			platform = "server"
		case "android", "linux":
			platform = parts[len(parts)-1]
		}
	}
	if platform != "" {
		parts = parts[:len(parts)-1]
	}
	return strings.Join(parts, ""), platform
}

func metadataPathInside(path, parent string) bool {
	if parent == "" {
		return false
	}
	relative, err := filepath.Rel(strings.ToLower(parent), strings.ToLower(path))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func verifyCheckout(path string) bool {
	if !localCheckoutDirectory(path) {
		return false
	}
	gitPath := filepath.Join(path, ".git")
	git, err := os.Lstat(gitPath)
	if err != nil || git.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return false
	}
	if !git.IsDir() {
		if !git.Mode().IsRegular() || git.Size() > 4096 {
			return false
		}
		file, err := os.Open(gitPath)
		if err != nil {
			return false
		}
		body, err := io.ReadAll(io.LimitReader(file, 4097))
		_ = file.Close()
		pointer, ok := strings.CutPrefix(strings.TrimSpace(string(body)), "gitdir: ")
		if err != nil || len(body) > 4096 || !ok || pointer == "" {
			return false
		}
		if !filepath.IsAbs(pointer) {
			pointer = filepath.Join(path, pointer)
		}
		if !localCheckoutVolume(pointer) || !localCheckoutDirectory(pointer) {
			return false
		}
		gitPath = pointer
	}
	head, err := os.Lstat(filepath.Join(gitPath, "HEAD"))
	return err == nil && head.Mode().IsRegular() && head.Size() > 0
}

func localCheckoutDirectory(path string) bool {
	// Walk ancestors from the volume down, so a symlink or junction cannot
	// route an apparently local candidate to a network share.
	var ancestors []string
	for dir := path; len(ancestors) < 32; dir = filepath.Dir(dir) {
		ancestors = append(ancestors, dir)
		if filepath.Dir(dir) == dir {
			break
		}
	}
	if len(ancestors) == 0 || filepath.Dir(ancestors[len(ancestors)-1]) != ancestors[len(ancestors)-1] {
		return false
	}
	for i := len(ancestors) - 1; i >= 0; i-- {
		info, err := os.Lstat(ancestors[i])
		if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return false
		}
	}
	return true
}
