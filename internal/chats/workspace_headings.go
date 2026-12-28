package chats

import (
	"errors"
	"os"
	"path/filepath"
	"sort"

	"harness/internal/chatstore"
)

type workspaceHeading struct {
	Key   string `json:"key"`
	Path  string `json:"path"`
	Issue string `json:"issue,omitempty"`
}

func (s *Chats) workspaceHeadings(key, path string) (map[string]string, error) {
	store := s.Store()
	if store == nil {
		return nil, errors.New("The chat list is unavailable.")
	}
	entries, err := s.cachedEntries()
	if err != nil {
		return nil, err
	}
	archived := make(map[string]bool)
	for _, entry := range entries {
		if !entry.Metadata.ArchivedAt.IsZero() {
			archived[entry.Metadata.ID] = true
		}
	}
	seeds := make(map[string]string)
	for _, entry := range s.registry.ListEntries() {
		if entry.Role == "b" && !entry.Scratch && entry.Workspace != "" && !archived[entry.ID] {
			seeds[chatstore.WorkspaceKey(entry.Workspace)] = entry.Workspace
		}
	}
	return store.WorkspaceHeadings(seeds, key, path)
}

func (s *Chats) listedWorkspaces() ([]workspaceHeading, error) {
	paths, err := s.workspaceHeadings("", "")
	if err != nil {
		return nil, err
	}
	rows := make([]workspaceHeading, 0, len(paths))
	for key, path := range paths {
		rows = append(rows, workspaceHeading{Key: key, Path: path, Issue: workspaceHeadingIssue(path)})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows, nil
}

func workspaceHeadingIssue(path string) string {
	info, err := os.Stat(path)
	if err == nil && info.IsDir() {
		return ""
	}
	volume := filepath.VolumeName(path)
	if volume != "" {
		if _, err := os.Stat(volume + string(os.PathSeparator)); err != nil {
			return "The drive is unavailable."
		}
	}
	return "The folder is missing or inaccessible."
}

func (s *Chats) WorkspaceHeadingPath(key string) (string, error) {
	paths, err := s.workspaceHeadings("", "")
	if err != nil {
		return "", err
	}
	path := paths[key]
	if path == "" {
		return "", errors.New("That folder is no longer in the chat list.")
	}
	if issue := workspaceHeadingIssue(path); issue != "" {
		return "", errors.New(issue)
	}
	return path, nil
}
