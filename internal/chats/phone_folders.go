package chats

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"harness/internal/chatstore"
	"harness/internal/events"
	"harness/internal/projection"
)

// PhoneFolders maps the labels that released phones send back to the desktop's
// workspace paths. Legacy storage groups have no entry in Paths.
type PhoneFolders struct {
	Names  []string
	Paths  map[string]string
	labels map[string]string
}

func phoneFolders(paths map[string]string, legacy []string) PhoneFolders {
	f := PhoneFolders{Names: []string{}, Paths: map[string]string{}, labels: map[string]string{}}
	used := map[string]bool{"default": true}
	for _, name := range legacy {
		used[strings.ToLower(name)] = true
	}
	keys := make([]string, 0, len(paths))
	counts := map[string]int{}
	for key, path := range paths {
		keys = append(keys, key)
		counts[strings.ToLower(filepath.Base(path))]++
	}
	slices.Sort(keys)
	for _, key := range keys {
		path := paths[key]
		base := filepath.Base(path)
		name := base
		if counts[strings.ToLower(base)] > 1 || used[strings.ToLower(base)] {
			name += " · " + filepath.Base(filepath.Dir(path))
		}
		stem := name
		for i := 2; used[strings.ToLower(name)]; i++ {
			name = fmt.Sprintf("%s (%d)", stem, i)
		}
		used[strings.ToLower(name)] = true
		f.Paths[name] = path
		f.labels[key] = name
		f.Names = append(f.Names, name)
	}
	return f
}

func (s *Chats) PhoneCatalog() (PhoneFolders, error) {
	if s.Store() == nil || s.registry == nil {
		return phoneFolders(nil, nil), nil
	}
	paths, err := s.workspaceHeadings("", "")
	if err != nil {
		return PhoneFolders{}, err
	}
	legacy, err := s.Folders()
	if err != nil {
		return PhoneFolders{}, err
	}
	f := phoneFolders(paths, legacy)
	s.mu.Lock()
	s.phoneLabels = f.labels
	s.mu.Unlock()
	return f, nil
}

func (s *Chats) FinishedFolderLabel(path string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if label := s.phoneLabels[chatstore.WorkspaceKey(path)]; label != "" {
		return label
	}
	return filepath.Base(path)
}

// PhoneRowFolder resolves a newly created chat without rebuilding the list.
func (s *Chats) PhoneRowFolder(id, legacy string) string {
	if s.registry != nil {
		if item, ok := s.registry.Get(id); ok {
			if path, scratch := item.WorkspaceLocation(); !scratch {
				s.mu.RLock()
				defer s.mu.RUnlock()
				return s.phoneLabels[chatstore.WorkspaceKey(path)]
			}
		}
	}
	return legacy
}

// PlacePhoneChats runs on list reads. Per-patch updates use the stream's row
// cache. The desktop ranks headings with recent chats first and then by key.
func (s *Chats) PlacePhoneChats(rows map[string]projection.Snapshot) PhoneFolders {
	f, err := s.PhoneCatalog()
	if err != nil {
		log.Printf("phone folder list: %T", err)
		return PhoneFolders{Names: []string{}}
	}
	if s.registry == nil {
		return f
	}
	legacy := map[string]bool{}
	type recent struct {
		id, name string
		at       time.Time
		active   bool
	}
	var order []recent
	for _, entry := range s.registry.ListEntries() {
		row, ok := rows[entry.ID]
		if !ok {
			continue
		}
		if !entry.Scratch {
			row.Folder = f.labels[chatstore.WorkspaceKey(entry.Workspace)]
			rows[entry.ID] = row
		} else if row.Folder != "" {
			legacy[row.Folder] = true
		}
		at, _ := time.Parse(time.RFC3339Nano, row.LastActivity)
		active := entry.Status == "running" || entry.Status == "queued" || entry.Status == "stopping" || entry.Status == "paused"
		if entry.Role == "b" && (!at.IsZero() || active) {
			order = append(order, recent{entry.ID, row.Folder, at, active})
		}
	}
	slices.SortFunc(order, func(a, b recent) int {
		if n := b.at.Compare(a.at); n != 0 {
			return n
		}
		return strings.Compare(a.id, b.id)
	})
	seen := map[string]bool{}
	names := []string{}
	for i, r := range order {
		if (i < 20 || r.active) && f.Paths[r.name] != "" && !seen[r.name] {
			names = append(names, r.name)
			seen[r.name] = true
		}
	}
	for _, name := range f.Names {
		if !seen[name] {
			names = append(names, name)
		}
	}
	var old []string
	for name := range legacy {
		old = append(old, name)
	}
	slices.Sort(old)
	f.Names = append(names, old...)
	return f
}

func (s *Chats) folderPatch(change map[string]any) {
	if bus := s.deps().Bus; bus != nil {
		bus.Publish(events.New(events.ChatListPatch, "", "", change))
	}
}

func (s *Chats) changeHeading(key, path string) (PhoneFolders, error) {
	before, err := s.PhoneCatalog()
	if err != nil {
		return PhoneFolders{}, err
	}
	legacy, err := s.Folders()
	if err != nil {
		return PhoneFolders{}, err
	}
	paths, err := s.workspaceHeadings(key, path)
	if err != nil {
		return PhoneFolders{}, err
	}
	after := phoneFolders(paths, legacy)
	s.mu.Lock()
	s.phoneLabels = after.labels
	s.mu.Unlock()
	if name := before.labels[key]; path == "" && name != "" {
		s.folderPatch(map[string]any{"operation": "delete", "path": name})
		for _, entry := range s.registry.ListEntries() {
			if !entry.Scratch && chatstore.WorkspaceKey(entry.Workspace) == key {
				s.folderPatch(map[string]any{"operation": "move", "session_id": entry.ID, "folder": ""})
			}
		}
	}
	for k, old := range before.labels {
		if name := after.labels[k]; name != "" && old != name {
			s.folderPatch(map[string]any{"operation": "rename", "path": old, "value": name, "workspace": after.Paths[name]})
		}
	}
	if name := after.labels[key]; path != "" && before.labels[key] == "" {
		s.folderPatch(map[string]any{"operation": "add", "path": name, "workspace": path})
		for _, entry := range s.registry.ListEntries() {
			if !entry.Scratch && chatstore.WorkspaceKey(entry.Workspace) == key {
				s.folderPatch(map[string]any{"operation": "move", "session_id": entry.ID, "folder": name})
			}
		}
	}
	return after, nil
}

func (s *Chats) PhoneHeading(path, parent, name, remove string) (int, any, error) {
	defer s.LockMutation()()
	if remove != "" {
		f, err := s.PhoneCatalog()
		if err != nil {
			return 0, nil, err
		}
		if f.Paths[remove] == "" {
			return 0, nil, refuse(400, "chat_folder_invalid", "folder")
		}
		if _, err := s.changeHeading(chatstore.WorkspaceKey(f.Paths[remove]), ""); err != nil {
			return 0, nil, err
		}
		return 200, map[string]string{"folder": remove}, nil
	}
	created := false
	if parent != "" {
		if !filepath.IsAbs(parent) || name == "" || chatstore.SanitizeName(name) != name || !filepath.IsLocal(name) {
			return 0, nil, refuse(400, "folder_name_invalid", "name")
		}
		path = filepath.Join(parent, name)
		if err := os.Mkdir(path, 0700); err != nil {
			if errors.Is(err, os.ErrExist) {
				return 0, nil, refuse(409, "folder_name_in_use", "name")
			}
			return 409, map[string]string{"error": "folder_create_failed", "reason": err.Error()}, nil
		}
		created = true
	}
	if !filepath.IsAbs(path) {
		return 0, nil, refuse(400, "chat_folder_invalid", "path")
	}
	path = filepath.Clean(path)
	if issue := workspaceHeadingIssue(path); issue != "" {
		return 404, map[string]string{"error": "folder_missing", "reason": issue}, nil
	}
	key := chatstore.WorkspaceKey(path)
	f, err := s.changeHeading(key, path)
	if err != nil {
		if created {
			err = errors.Join(err, os.Remove(path))
		}
		return 0, nil, err
	}
	return 200, map[string]string{"folder": f.labels[key], "path": path}, nil
}
