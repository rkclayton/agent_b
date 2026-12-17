package session

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// RealPath is where a path lands once the file system resolves every junction,
// symbolic link and reparse point on its way: the deepest ancestor that exists
// is resolved and the part not yet created is joined back on. the
// Callers use this to compare canonical filesystem locations.
func RealPath(path string) (string, error) {
	clean, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	existing := clean
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return clean, nil
		}
		existing = parent
	}
	resolved, err := finalPath(existing)
	if err != nil {
		return "", err
	}
	rest, err := filepath.Rel(existing, clean)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, rest), nil
}

func SamePath(left, right string) bool {
	if leftReal, err := RealPath(left); err == nil {
		left = leftReal
	}
	if rightReal, err := RealPath(right); err == nil {
		right = rightReal
	}
	return strings.EqualFold(filepath.Clean(left), filepath.Clean(right))
}

func PathWithin(root, candidate string) bool {
	if LexicalPathWithin(root, candidate, true) {
		return true
	}
	root, err := RealPath(root)
	if err != nil {
		return false
	}
	candidate, err = RealPath(candidate)
	if err != nil {
		return false
	}
	return LexicalPathWithin(root, candidate, true)
}

// LexicalPathWithin compares path components without resolving links or touching a share.
func LexicalPathWithin(root, candidate string, includeRoot bool) bool {
	separator := string(filepath.Separator)
	root = strings.TrimRight(filepath.Clean(root), separator)
	candidate = strings.TrimRight(filepath.Clean(candidate), separator)
	if runtime.GOOS == "windows" {
		root, candidate = strings.ToLower(root), strings.ToLower(candidate)
	}
	return includeRoot && root == candidate || strings.HasPrefix(candidate, root+separator)
}
